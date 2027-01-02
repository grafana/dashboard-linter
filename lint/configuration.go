package lint

import (
	"fmt"
	"os"
	"strconv"

	yaml "gopkg.in/yaml.v3"
)

// ConfigurationFile contains a map for rule exclusions, and warnings, where the key is the
// rule name to be excluded or downgraded to a warning
type ConfigurationFile struct {
	Exclusions  map[string]*ConfigurationRuleEntries `yaml:"exclusions"`
	Warnings    map[string]*ConfigurationRuleEntries `yaml:"warnings"`
	MultiSelect MultiSelectConfig                    `yaml:"multiSelect"`
	Verbose     bool                                 `yaml:"-"`
	Autofix     bool                                 `yaml:"-"`
}

// MultiSelectConfig enables the two advisory checks independently.
type MultiSelectConfig struct {
	WarnOnBlankAllValue bool                 `yaml:"warnOnBlankAllValue"`
	SingleValueStats    []ConfigurationEntry `yaml:"singleValueStats"`
}

type ConfigurationRuleEntries struct {
	Reason  string               `json:"reason,omitempty"`
	Entries []ConfigurationEntry `json:"entries,omitempty"`
}

// ConfigurationEntry will exist precisely once for every instance of a rule violation you wish
// exclude or downgrade to a warning. Each ConfigurationEntry will have to be an *exact* match
// to the combination of attributes set. Reason will not be evaluated, and is an opportunity for
// the author to explain why the exception, or downgrade to warning exists.
type ConfigurationEntry struct {
	Reason    string `json:"reason,omitempty"`
	Dashboard string `json:"dashboard,omitempty"`
	Panel     string `json:"panel,omitempty"`
	// Alerts are currently included, so we can read in configuration for Mixtool.
	Alert string `json:"alert,omitempty"`
	// This gets (un)marshalled as a string, because a 0 index is valid, but also the zero value of an int
	TargetIdx string `json:"targetIdx"`
}

// UnmarshalYAML accepts the documented targetIdx and the legacy lowercase spelling.
func (ce *ConfigurationEntry) UnmarshalYAML(node *yaml.Node) error {
	type entry ConfigurationEntry
	var raw struct {
		EntryData entry   `yaml:",inline"`
		Index     *string `yaml:"targetIdx"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	*ce = ConfigurationEntry(raw.EntryData)
	if raw.Index != nil {
		ce.TargetIdx = *raw.Index
	}
	return nil
}

func (cre *ConfigurationRuleEntries) AddEntry(e ConfigurationEntry) {
	cre.Entries = append(cre.Entries, e)
}

func (ce *ConfigurationEntry) IsMatch(r ResultContext) bool {
	if ce.Dashboard != "" && r.Dashboard != nil && ce.Dashboard != r.Dashboard.Title {
		return false
	}

	if ce.Panel != "" && r.Panel != nil && ce.Panel != r.Panel.Title {
		return false
	}

	if r.Target != nil && ce.TargetIdx != "" {
		idx, err := strconv.Atoi(ce.TargetIdx)
		if err == nil && idx != r.Target.Idx {
			return false
		}
	}

	return true
}

func (cf *ConfigurationFile) excluded(name string, res ResultContext) bool {
	exclusions, ok := cf.Exclusions[name]
	if exclusions == nil || len(exclusions.Entries) == 0 {
		return ok
	}
	for _, entry := range exclusions.Entries {
		if entry.IsMatch(res) {
			return true
		}
	}
	return false
}

func (cf *ConfigurationFile) Apply(res ResultContext) ResultContext {
	// Mixtool applies exclusions after running NewRuleSet. Recheck only targets
	// where an excluded dedicated rule could have suppressed a matcher error.
	if res.Rule.Name() == "target-multiselect-rule" && res.Dashboard != nil && res.Panel != nil && res.Target != nil &&
		(cf.excluded("target-job-rule", res) || cf.excluded("target-instance-rule", res)) {
		findings := newTargetMultiSelectRule(cf).fn(*res.Dashboard, *res.Panel, *res.Target)
		if len(findings.Results) > 0 {
			res.Result.Results = make([]FixableResult, len(findings.Results))
			for i, finding := range findings.Results {
				res.Result.Results[i] = FixableResult{Result: finding.Result}
			}
		}
	}

	if cf.excluded(res.Rule.Name(), res) {
		for i, r := range res.Result.Results {
			r.Severity = Exclude
			r.Message += " (Excluded)"
			res.Result.Results[i] = r
		}
	}

	{
		warnings, ok := cf.Warnings[res.Rule.Name()]
		matched := false
		if warnings != nil {
			for _, ce := range warnings.Entries {
				if ce.IsMatch(res) {
					matched = true
				}
			}
			if len(warnings.Entries) == 0 {
				matched = true
			}
		} else if ok {
			matched = true
		}
		if matched {
			for i, r := range res.Result.Results {
				if r.Severity == Error {
					res.Result.Results[i].Severity = Warning
				}
			}
		}
	}

	{
		for i, r := range res.Result.Results {
			if !cf.Verbose && r.Severity == Success {
				r.Severity = Quiet
				res.Result.Results[i] = r
			}
		}
	}

	return res
}

func NewConfigurationFile() *ConfigurationFile {
	return &ConfigurationFile{
		Exclusions: map[string]*ConfigurationRuleEntries{},
		Warnings:   map[string]*ConfigurationRuleEntries{},
	}
}

func (cf *ConfigurationFile) Load(path string) error {
	f, err := os.Open(path)
	if err != nil && os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	dec := yaml.NewDecoder(f)
	if err = dec.Decode(cf); err != nil {
		return fmt.Errorf("could not unmarshal lint configuration %s: %w", path, err)
	}
	return nil
}
