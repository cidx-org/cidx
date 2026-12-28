package commands

import (
	"strings"
	"testing"
)

// The options are judged before cidx.toml is even looked for: a mistake in them
// must never end in a run on the ordinary network.
func TestRunRefusesNetworkOptionsItCannotHonour(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"another network":           {[]string{"--network", "host"}, "only accepts"},
		"a value that did not come": {[]string{"--network", ""}, "no value"},
		"a hostname":                {[]string{"--network", "public", "--allow-destination", "proxmox.lan:8006"}, "expected <ip>:<port>"},
		"a range":                   {[]string{"--network", "public", "--allow-destination", "10.0.0.0/8:22"}, "expected <ip>:<port>"},
		"an opening alone":          {[]string{"--allow-destination", "10.0.0.5:22"}, "--network public"},
		"one bad opening of two":    {[]string{"--network", "public", "--allow-destination", "10.0.0.5:22", "--allow-destination", "10.0.0.6"}, "10.0.0.6"},
	} {
		t.Run(name, func(t *testing.T) {
			err := NewApp().Run(append(append([]string{"cidx", "run"}, c.args...), "probe"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("error = %v, want one saying %q", err, c.want)
			}
		})
	}
}

func TestRunHelpDescribesTheNetworkOptions(t *testing.T) {
	run := resolveCommand(NewApp().Commands, []string{"run"})
	if run == nil {
		t.Fatal("no run command")
	}
	names := flagNames(run.Flags)
	for _, flag := range []string{"network", "allow-destination"} {
		found := false
		for _, name := range names {
			found = found || strings.Contains(name, flag)
		}
		if !found || !strings.Contains(run.Description, "--"+flag) {
			t.Errorf("--%s is not declared and shown in the examples of `cidx run --help`", flag)
		}
	}
}
