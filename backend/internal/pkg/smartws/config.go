package smartws

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// NewPoolFromEnv configures the independent HTTP-to-WS pool. Native WS ingress
// has its own GATEWAY_OPENAI_WS_* settings. Invalid overrides start no workers.
func NewPoolFromEnv(dial ...DialFunc) (*Pool, error) {
	c := defaultPoolConfig(dial...)
	if err := configurePoolEnvironment(&c, os.LookupEnv); err != nil {
		return nil, err
	}
	return newPool(c), nil
}

func configurePoolEnvironment(c *poolConfig, lookup func(string) (string, bool)) error {
	next := *c
	wait, coldWait := int(next.wait.Milliseconds()), int(next.coldWait.Milliseconds())
	for _, field := range []struct {
		name     string
		target   *int
		min, max int
	}{
		{"SMARTWS_MAX_CONNS_PER_IDENTITY", &next.perKey, 1, 4096},
		{"SMARTWS_MAX_CONNS_PER_ACCOUNT", &next.perAccount, 1, 8192},
		{"SMARTWS_MAX_CONNS_GLOBAL", &next.hardCapacity, 1, 65536},
		{"SMARTWS_WAIT_TIMEOUT_MS", &wait, 0, 30000},
		{"SMARTWS_COLD_WAIT_TIMEOUT_MS", &coldWait, 0, 5000},
	} {
		raw, exists := lookup(field.name)
		if !exists {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || n < field.min || n > field.max {
			return fmt.Errorf("%s must be an integer between %d and %d", field.name, field.min, field.max)
		}
		*field.target = n
	}
	if next.perKey > next.perAccount || next.perAccount > next.hardCapacity {
		return fmt.Errorf("SMARTWS connection limits must satisfy identity <= account <= global")
	}
	if coldWait > wait {
		return fmt.Errorf("SMARTWS_COLD_WAIT_TIMEOUT_MS must not exceed SMARTWS_WAIT_TIMEOUT_MS")
	}
	next.wait = time.Duration(wait) * time.Millisecond
	next.coldWait = time.Duration(coldWait) * time.Millisecond
	*c = next
	return nil
}
