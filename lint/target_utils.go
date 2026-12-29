package lint

import (
	"fmt"

	"github.com/prometheus/prometheus/model/labels"
)

// Match a complete standard reference, excluding formatted and composite values.
func referencesVariable(value, name string) bool {
	return value == "$"+name || value == "${"+name+"}" || value == "[["+name+"]]"
}

func checkForMatcher(selector []*labels.Matcher, name string, ty labels.MatchType, value string) error {
	var result error
	result = fmt.Errorf("%s selector not found", name)

	for _, matcher := range selector {
		if matcher.Name != name {
			continue
		}
		matchesValue := matcher.Value == value || (value == "$"+name && referencesVariable(matcher.Value, name))
		if matcher.Type == ty && matchesValue {
			result = nil
			break
		}

		if matcher.Type != ty {
			result = fmt.Errorf("%s selector is %s, not %s", name, matcher.Type, ty)
		}

		if !matchesValue {
			result = fmt.Errorf("%s selector is %s, not %s", name, matcher.Value, value)
		}
	}

	return result
}
