package lint

import (
	"fmt"

	"github.com/prometheus/prometheus/model/labels"
)

// Match a complete standard reference, excluding formatted and composite values.
func referencesVariable(value, name string) bool {
	return value == "$"+name || value == "${"+name+"}" || value == "[["+name+"]]"
}

// Return the exact matcher diagnosed by the dedicated rule. A selector
// may contain several constraints on a label, including a valid required one.
func requiredMatcherConflict(selector []*labels.Matcher, name string) *labels.Matcher {
	var conflict *labels.Matcher
	for _, m := range selector {
		if m.Name != name || !referencesVariable(m.Value, name) {
			continue
		}
		if m.Type == labels.MatchRegexp {
			return nil
		}
		if conflict == nil || conflict.Type == labels.MatchNotRegexp {
			conflict = m
		}
	}
	return conflict
}

func checkRequiredMatcher(selector []*labels.Matcher, name string) error {
	if m := requiredMatcherConflict(selector, name); m != nil {
		switch m.Type {
		case labels.MatchNotEqual:
			return fmt.Errorf("%s selector uses !=. Use !~ to preserve negation. This rule separately requires a positive %s filter", name, name)
		case labels.MatchNotRegexp:
			return fmt.Errorf("negative %s selector does not supply the required positive filter", name)
		default:
			return fmt.Errorf("%s selector is %s, not =~", name, m.Type)
		}
	}
	result := fmt.Errorf("%s selector not found", name)
	for _, m := range selector {
		if m.Name != name {
			continue
		}
		if referencesVariable(m.Value, name) && m.Type == labels.MatchRegexp {
			return nil
		}
		result = fmt.Errorf("%s selector is %s, not $%s", name, m.Value, name)
	}
	return result
}
