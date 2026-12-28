package executor

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/cidx-org/cidx/v3/pkg/config"
	"github.com/cidx-org/cidx/v3/pkg/presets"
	"github.com/sirupsen/logrus"
)

func TestQuotedCommandGivesTheArgumentsOfAShell(t *testing.T) {
	t.Setenv("CIDX_TEST_VALUE", `it's "two words"`)
	t.Setenv("CIDX_TEST_PAIR", "a b")

	tests := []struct {
		name    string
		command string
		want    []string
	}{
		{"bash -c", `bash -c 'while ((SECONDS < 90)); do cargo test --locked || exit 1; done'`,
			[]string{"bash", "-c", "while ((SECONDS < 90)); do cargo test --locked || exit 1; done"}},
		{"/bin/sh -c", `/bin/sh -c 'echo a && echo b'`, []string{"/bin/sh", "-c", "echo a && echo b"}},
		{"quoted option value", `outil --message 'deux mots'`, []string{"outil", "--message", "deux mots"}},
		{"double quotes", `outil "deux mots" fin`, []string{"outil", "deux mots", "fin"}},
		{"quotes inside a word", `outil --m='deux mots'"et trois"`, []string{"outil", "--m=deux motset trois"}},
		{"the other quote is a letter", `outil "it's" 'say "hi"'`, []string{"outil", "it's", `say "hi"`}},
		{"empty argument", `outil '' ""`, []string{"outil", "", ""}},
		{"backslash outside quotes", `outil deux\ mots \'`, []string{"outil", "deux mots", "'"}},
		{"backslash in double quotes", `outil "\"a\" \n \\"`, []string{"outil", `"a" \n \`}},
		{"backslash in single quotes", `outil 'a\'`, []string{"outil", `a\`}},
		{"no pattern, pipe or semicolon", `outil *.go | cat ; ls 'a b'`, []string{"outil", "*.go", "|", "cat", ";", "ls", "a b"}},
		{"no variable in single quotes", `bash -c 'echo $CIDX_TEST_PAIR'`, []string{"bash", "-c", "echo $CIDX_TEST_PAIR"}},
		{"variable in double quotes stays one argument", `outil "$CIDX_TEST_VALUE"`, []string{"outil", `it's "two words"`}},
		{"quotes of a value are letters", `outil $CIDX_TEST_VALUE`, []string{"outil", "it's", `"two`, `words"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, got, err := ResolveCommand(&config.ContainerConfig{Name: "tool", Command: tt.command})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("arguments of %s = %q, want %q", tt.command, got, tt.want)
			}
		})
	}
}

// splitAsIn3162 is how 3.16.2 split an expanded command, kept as the reference.
func splitAsIn3162(command string) []string {
	command = strings.TrimSpace(command)
	script, ok := strings.CutPrefix(command, "sh -c ")
	if !ok {
		return strings.Fields(command)
	}
	script = strings.TrimSpace(script)
	if len(script) >= 2 && (script[0] == '\'' || script[0] == '"') && script[len(script)-1] == script[0] {
		script = script[1 : len(script)-1]
	}
	return []string{"sh", "-c", script}
}

func TestCatalogueCommandsKeepTheirArguments(t *testing.T) {
	catalogue, err := presets.Catalogue()
	if err != nil {
		t.Fatal(err)
	}
	if len(catalogue) == 0 {
		t.Fatal("empty catalogue")
	}
	for name, preset := range catalogue {
		t.Run(name, func(t *testing.T) {
			expanded := presets.ExpandCommand(preset.Command, preset.Env)
			want := splitAsIn3162(expanded)
			switch {
			case presets.ReplacesEntrypoint(preset.Entrypoint):
				want = []string{expanded}
			case name == "test-hot-reload":
				// The one preset that quotes outside `sh -c `: it printed its quotes.
				want = []string{"echo", "Hot reload works!"}
			}
			_, got, err := ResolveCommand(&config.ContainerConfig{
				Name: name, Command: preset.Command, Env: preset.Env, Entrypoint: preset.Entrypoint,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("arguments = %q, want %q", got, want)
			}
		})
	}
}

func TestRunRefusesAnUnclosedQuote(t *testing.T) {
	// No client: reaching Docker would panic.
	e := &DockerExecutor{logger: logrus.New(), quiet: true}
	for _, command := range []string{`bash -c 'echo a`, `outil "a b`, `sh -c 'echo a`} {
		err := e.Run(context.Background(), &config.ContainerConfig{Name: "my-check", Command: command})
		if err == nil || !strings.Contains(err.Error(), "my-check") || !strings.Contains(err.Error(), "never closed") {
			t.Errorf("Run(%s) = %v, want a refusal naming the container", command, err)
		}
	}
}

func TestDryRunShowsSingleQuotedTextAsWritten(t *testing.T) {
	t.Setenv("CIDX_TEST_PAIR", "a b")
	shown, _, err := ResolveCommand(&config.ContainerConfig{Command: `bash -c 'echo $CIDX_TEST_PAIR' "$CIDX_TEST_PAIR"`})
	if want := `bash -c 'echo $CIDX_TEST_PAIR' "a b"`; err != nil || shown != want {
		t.Errorf("shown = %q, %v, want %q", shown, err, want)
	}
}

// A container 3.16.2 created from the same command text holds the wrong
// arguments; every other command keeps its key, and its container.
func TestReuseKeyChangesOnlyForQuotesOutsideShC(t *testing.T) {
	host := HostIdentity{UID: 1000, GID: 1000}
	for command, changes := range map[string]bool{
		`bash -c 'echo a'`: true,
		`sh -c 'echo a'`:   false,
		`trivy fs .`:       false,
	} {
		c := &config.ContainerConfig{Name: "tool", Image: "example/tool:1.0", Command: command}
		before := configHash(c.Image, command, "", nil, nil, nil, "1000:1000\x00")
		if got := ReuseKey(c, command, nil, host) != before; got != changes {
			t.Errorf("%s: key changed = %v, want %v", command, got, changes)
		}
	}
}
