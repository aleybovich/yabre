package yabre

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Severity represents the level of a validation issue.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// ValidationIssue represents a single validation problem found in a rule set.
type ValidationIssue struct {
	Severity      Severity
	ConditionName string // which condition the issue relates to (empty for rule-set-level issues)
	Message       string
}

type ValidationIssues []ValidationIssue

func (v ValidationIssues) String() string {
	msgs := make([]string, len(v))
	for i, issue := range v {
		msgs[i] = issue.String()
	}
	return strings.Join(msgs, "\n")
}

// ValidationResult groups all issues found during a validation pass.
type ValidationResult struct {
	Errors   ValidationIssues
	Warnings ValidationIssues
}

func (e ValidationResult) String() string {
	msgs := []string{}
	warns := e.Warnings.String()
	if warns != "" {
		warns = "Warnings:\n" + strings.ReplaceAll(warns, "\n", "\n    ")
		msgs = append(msgs, warns)
	}
	errs := e.Errors.String()
	if errs != "" {
		errs = "Errors:\n" + strings.ReplaceAll(errs, "\n", "\n    ")
		msgs = append(msgs, errs)
	}
	return strings.Join(msgs, "\n")
}

func (v ValidationIssue) String() string {
	if v.ConditionName != "" {
		return fmt.Sprintf("[%s] %s: %s", v.Severity, v.ConditionName, v.Message)
	}
	return fmt.Sprintf("[%s] %s", v.Severity, v.Message)
}

// ValidateRules checks a Rules struct for circular dependencies in the condition graph.
// It traverses all possible paths from every condition and reports any cycles found.
// Returns a list of validation issues (errors for cycles, warnings for unreachable conditions).
func ValidateRules(rules *Rules) []ValidationIssue {
	var issues []ValidationIssue

	// Check for circular dependencies in condition chains
	cycles := detectConditionCycles(rules)
	issues = append(issues, cycles...)

	// Check for dangling next references
	issues = append(issues, detectDanglingReferences(rules)...)

	// Check for unreachable conditions
	issues = append(issues, detectUnreachableConditions(rules)...)

	// Check switch condition semantics
	issues = append(issues, validateSwitchConditions(rules)...)

	return issues
}

// detectConditionCycles finds cycles in the condition graph using DFS. Each edge that leads
// back to a condition on the current path closes one cycle, so a cycle is reported once no
// matter how many conditions it contains. Conditions are visited in sorted order to keep
// the result stable between runs.
//
// When many cycles overlap, not every combination is listed, but a rule set with any cycle
// always produces at least one issue.
func detectConditionCycles(rules *Rules) []ValidationIssue {
	var issues []ValidationIssue
	var path []string
	visited := make(map[string]bool)

	var walk func(name string)
	walk = func(name string) {
		if start := slices.Index(path, name); start >= 0 {
			issues = append(issues, newCycleIssue(path[start:]))
			return
		}
		condition, ok := rules.Conditions[name]
		if !ok || visited[name] {
			// Dangling references are handled separately
			return
		}
		visited[name] = true

		path = append(path, name)
		for _, next := range nextConditions(&condition) {
			walk(next)
		}
		path = path[:len(path)-1]
	}

	for _, name := range slices.Sorted(maps.Keys(rules.Conditions)) {
		walk(name)
	}

	return issues
}

// newCycleIssue reports a cycle, starting its path from the alphabetically first condition.
func newCycleIssue(cycle []string) ValidationIssue {
	first := slices.Index(cycle, slices.Min(cycle))
	path := slices.Concat(cycle[first:], cycle[:first+1])
	return ValidationIssue{
		Severity:      SeverityError,
		ConditionName: path[0],
		Message:       fmt.Sprintf("circular dependency detected: %s", formatCyclePath(path)),
	}
}

// nextConditions returns the sorted unique names of the conditions that a condition can lead to.
func nextConditions(condition *Condition) []string {
	var names []string
	if condition.True != nil && condition.True.Next != "" {
		names = append(names, condition.True.Next)
	}
	if condition.False != nil && condition.False.Next != "" {
		names = append(names, condition.False.Next)
	}
	for _, sc := range condition.Cases {
		if sc.Next != "" {
			names = append(names, sc.Next)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// detectDanglingReferences checks that all next references point to existing conditions.
func detectDanglingReferences(rules *Rules) []ValidationIssue {
	var issues []ValidationIssue

	for name, condition := range rules.Conditions {
		if condition.True != nil && condition.True.Next != "" {
			if _, ok := rules.Conditions[condition.True.Next]; !ok {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityError,
					ConditionName: name,
					Message:       fmt.Sprintf("true branch references non-existent condition '%s'", condition.True.Next),
				})
			}
		}
		if condition.False != nil && condition.False.Next != "" {
			if _, ok := rules.Conditions[condition.False.Next]; !ok {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityError,
					ConditionName: name,
					Message:       fmt.Sprintf("false branch references non-existent condition '%s'", condition.False.Next),
				})
			}
		}
		// Check switch case next references
		for key, sc := range condition.Cases {
			if sc.Next != "" {
				if _, ok := rules.Conditions[sc.Next]; !ok {
					issues = append(issues, ValidationIssue{
						Severity:      SeverityError,
						ConditionName: name,
						Message:       fmt.Sprintf("switch case '%s' references non-existent condition '%s'", key, sc.Next),
					})
				}
			}
		}
	}

	return issues
}

// detectUnreachableConditions finds conditions that are never referenced by any other
// condition's next pointer and are not the default condition.
func detectUnreachableConditions(rules *Rules) []ValidationIssue {
	var issues []ValidationIssue

	referenced := make(map[string]bool)

	// The default condition is always reachable (it's the entry point)
	if rules.DefaultCondition != nil {
		referenced[rules.DefaultCondition.Name] = true
	}

	// Collect all conditions referenced via next pointers
	for _, condition := range rules.Conditions {
		if condition.True != nil && condition.True.Next != "" {
			referenced[condition.True.Next] = true
		}
		if condition.False != nil && condition.False.Next != "" {
			referenced[condition.False.Next] = true
		}
		// Include switch case next references
		for _, sc := range condition.Cases {
			if sc.Next != "" {
				referenced[sc.Next] = true
			}
		}
	}

	for name := range rules.Conditions {
		if !referenced[name] {
			issues = append(issues, ValidationIssue{
				Severity:      SeverityWarning,
				ConditionName: name,
				Message:       "condition is unreachable (not referenced by any other condition and is not the default)",
			})
		}
	}

	return issues
}

// ValidateLibraryDependencies checks for circular dependencies in the library's
// require chains (rule set A requires B which requires A).
func (rl *RulesLibrary) ValidateLibraryDependencies() []ValidationIssue {
	var issues []ValidationIssue

	for name := range rl.rulePaths {
		path := make(map[string]bool)
		chain := []string{}
		if cycle := rl.walkRequireDeps(name, path, chain); cycle != nil {
			issues = append(issues, *cycle)
		}
	}

	// Deduplicate
	seen := make(map[string]bool)
	var deduplicated []ValidationIssue
	for _, issue := range issues {
		if !seen[issue.Message] {
			seen[issue.Message] = true
			deduplicated = append(deduplicated, issue)
		}
	}

	return deduplicated
}

// walkRequireDeps performs DFS through the require dependency graph.
func (rl *RulesLibrary) walkRequireDeps(name string, path map[string]bool, chain []string) *ValidationIssue {
	if path[name] {
		// Build the cycle path for a clear error message
		cycleStart := 0
		for i, n := range chain {
			if n == name {
				cycleStart = i
				break
			}
		}
		cyclePath := append(chain[cycleStart:], name)
		return &ValidationIssue{
			Severity: SeverityError,
			Message:  fmt.Sprintf("circular require dependency: %s", formatCyclePath(cyclePath)),
		}
	}

	path[name] = true
	chain = append(chain, name)

	for _, dep := range rl.dependencies[name] {
		if issue := rl.walkRequireDeps(dep, path, chain); issue != nil {
			return issue
		}
	}

	delete(path, name)
	return nil
}

// validateSwitchConditions checks switch-specific semantics.
func validateSwitchConditions(rules *Rules) []ValidationIssue {
	var issues []ValidationIssue

	for name, condition := range rules.Conditions {
		// Check for unknown type values
		if condition.Type != "" && condition.Type != ConditionTypeBool && condition.Type != ConditionTypeSwitch {
			issues = append(issues, ValidationIssue{
				Severity:      SeverityError,
				ConditionName: name,
				Message:       fmt.Sprintf("unknown condition type '%s' (valid values: '%s', '%s')", condition.Type, ConditionTypeBool, ConditionTypeSwitch),
			})
			continue
		}

		if condition.IsSwitch() {
			// Switch conditions must not have true/false branches
			if condition.True != nil || condition.False != nil {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityError,
					ConditionName: name,
					Message:       "switch condition must not have 'true' or 'false' branches",
				})
			}
			// Switch conditions must have at least one case
			if len(condition.Cases) == 0 {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityError,
					ConditionName: name,
					Message:       "switch condition must have at least one case",
				})
			}
			// Warn if no default case
			if _, hasDefault := condition.Cases["default"]; !hasDefault {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityWarning,
					ConditionName: name,
					Message:       "switch condition has no 'default' case; unmatched values will terminate silently",
				})
			}
			// Check for colliding sanitized case keys
			sanitizedKeys := make(map[string]string) // sanitized → original key
			for key := range condition.Cases {
				sanitized := sanitizeJSIdentifier(key)
				if existing, collision := sanitizedKeys[sanitized]; collision {
					issues = append(issues, ValidationIssue{
						Severity:      SeverityError,
						ConditionName: name,
						Message:       fmt.Sprintf("switch case keys '%s' and '%s' collide after sanitization (both become '%s')", existing, key, sanitized),
					})
				} else {
					sanitizedKeys[sanitized] = key
				}
			}
		} else {
			// Non-switch conditions must not have cases
			if len(condition.Cases) > 0 {
				issues = append(issues, ValidationIssue{
					Severity:      SeverityError,
					ConditionName: name,
					Message:       "'cases' is only valid on switch conditions (set type: switch)",
				})
			}
		}
	}

	return issues
}

func formatCyclePath(path []string) string {
	var result strings.Builder
	for i, name := range path {
		if i > 0 {
			result.WriteString(" -> ")
		}
		result.WriteString(name)
	}
	return result.String()
}
