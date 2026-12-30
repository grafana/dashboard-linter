package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLintFixPreservesDashboard(t *testing.T) {
	oldFix, oldConfig := lintAutofixFlag, lintConfigFlag
	t.Cleanup(func() { lintAutofixFlag, lintConfigFlag = oldFix, oldConfig })
	lintAutofixFlag = true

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
	filename := filepath.Join(t.TempDir(), "dashboard.json")
	require.NoError(t, os.WriteFile(filename, fmt.Appendf(nil, dashboard, true, 1), 0600))
	want := fmt.Sprintf(dashboard, false, 2)
	for range 2 {
		require.NoError(t, lintCmd.RunE(lintCmd, []string{filename}))
		got, err := os.ReadFile(filename)
		require.NoError(t, err)
		require.JSONEq(t, want, string(got))
	}
}

func TestLintFixHonorsExclusions(t *testing.T) {
	oldFix, oldConfig, oldStrict := lintAutofixFlag, lintConfigFlag, lintStrictFlag
	t.Cleanup(func() { lintAutofixFlag, lintConfigFlag, lintStrictFlag = oldFix, oldConfig, oldStrict })
	lintAutofixFlag, lintConfigFlag, lintStrictFlag = true, "", true

	dir := t.TempDir()
	const config = `exclusions:
  uneditable-dashboard:
    entries:
      - dashboard: Test
  template-datasource-rule:
warnings:
  uneditable-dashboard:
  template-on-time-change-reload-rule:
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".lint"), []byte(config), 0600))
	filename := filepath.Join(dir, "dashboard.json")
	const dashboard = `{
		"title": "Test", "editable": true,
		"templating": {"list": [{"type": "query", "name": "job", "query": "up"%s}]}
	}`
	require.NoError(t, os.WriteFile(filename, fmt.Appendf(nil, dashboard, ""), 0600))
	want := fmt.Sprintf(dashboard, `, "refresh": 2`)
	for range 2 {
		require.NoError(t, lintCmd.RunE(lintCmd, []string{filename}))
		got, err := os.ReadFile(filename)
		require.NoError(t, err)
		require.JSONEq(t, want, string(got))
	}
}
