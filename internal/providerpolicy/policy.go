package providerpolicy

import (
	"fmt"
	"os"
	"strings"
)

const disabledProvidersEnv = "VALS_DISABLED_PROVIDERS"

// CheckEnabled rejects a provider named in the process environment's deny list.
func CheckEnabled(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}

	for entry := range strings.SplitSeq(os.Getenv(disabledProvidersEnv), ",") {
		if strings.EqualFold(strings.TrimSpace(entry), name) {
			return fmt.Errorf("provider %q is disabled by %s", name, disabledProvidersEnv)
		}
	}
	return nil
}
