package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// runLintFix runs "lint --fix --strict=<strict>" on filename and returns what it printed.
func runLintFix(t *testing.T, filename string, strict bool) (string, error) {
	t.Helper()
	oldFix, oldConfig, oldStrict, oldStdout := lintAutofixFlag, lintConfigFlag, lintStrictFlag, os.Stdout
	defer func() {
		lintAutofixFlag, lintConfigFlag, lintStrictFlag, os.Stdout = oldFix, oldConfig, oldStrict, oldStdout
	}()

	stdout, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	require.NoError(t, err)
	lintAutofixFlag, lintConfigFlag, lintStrictFlag, os.Stdout = true, "", strict, stdout
	lintErr := lintCmd.RunE(lintCmd, []string{filename})
	require.NoError(t, stdout.Close())

	output, err := os.ReadFile(stdout.Name())
	require.NoError(t, err)
	return string(output), lintErr
}

func writeFile(t *testing.T, filename, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filename, []byte(content), 0600))
}

func readFile(t *testing.T, filename string) string {
	t.Helper()
	content, err := os.ReadFile(filename)
	require.NoError(t, err)
	return string(content)
}

func TestLintFixPreservesDashboard(t *testing.T) {
	const dashboard = `{
		"title": "Test", "editable": %t, "custom": {"enabled": true},
		"panels": [
			{"type": "timeseries", "title": "Up", "custom": [1, 2]},
			{"type": "text", "title": "Notes"}
		],
		"templating": {"list": [
			{"type": "custom", "name": "env"},
			{"type": "query", "name": "job", "query": "label_values(job)", "refresh": %d}
		]}
	}`

	for _, tc := range []struct {
		name   string
		format string
	}{
		{name: "classic", format: dashboard},
		{name: "wrapped in spec", format: `{"spec": ` + dashboard + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "dashboard.json")
			writeFile(t, filename, fmt.Sprintf(tc.format, true, 1))

			output, err := runLintFix(t, filename, false)
			require.NoError(t, err)
			require.Contains(t, output, "(fixed)")
			fixed := readFile(t, filename)
			require.Equal(t, fmt.Sprintf(tc.format, false, 2), fixed)

			output, err = runLintFix(t, filename, false)
			require.NoError(t, err)
			require.NotContains(t, output, "(fixed)")
			require.Equal(t, fixed, readFile(t, filename))
		})
	}
}

func TestLintFixHonorsExclusions(t *testing.T) {
	const config = `exclusions:
  uneditable-dashboard:
    entries:
      - dashboard: Test
  template-datasource-rule:
warnings:
  uneditable-dashboard:
  template-on-time-change-reload-rule:
`
	// The query variable has no refresh, so fixing it has to add the field.
	const dashboard = `{
		"title": "Test", "editable": true,
		"templating": {"list": [{"type": "query", "name": "job", "query": "up"%s}]}
	}`
	dir := t.TempDir()
	filename := filepath.Join(dir, "dashboard.json")
	writeFile(t, filepath.Join(dir, ".lint"), config)
	writeFile(t, filename, fmt.Sprintf(dashboard, ""))

	_, err := runLintFix(t, filename, true)

	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(dashboard, `, "refresh": 2`), readFile(t, filename))
}

func TestLintFixReportsResultsOnError(t *testing.T) {
	const dashboard = `{"title": "Test", "editable": true, "panels": [{"type": "text", "title": "a", "title": "b"}]}`
	filename := filepath.Join(t.TempDir(), "dashboard.json")
	writeFile(t, filename, dashboard)

	output, err := runLintFix(t, filename, false)

	require.ErrorContains(t, err, "not writing fixes: check the dashboard for duplicate keys or invalid UTF-8")
	require.Contains(t, output, "Dashboard 'Test' is editable")
	require.NotContains(t, output, "(fixed)")
	require.Equal(t, dashboard, readFile(t, filename))
}
