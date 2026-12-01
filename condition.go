package yabre

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dop251/goja"
)

// ConditionType defines the evaluation mode of a condition.
type ConditionType string

const (
	// ConditionTypeBool is the default binary (true/false) condition type.
	ConditionTypeBool ConditionType = "bool"
	// ConditionTypeSwitch is a multi-value branching condition whose check returns a string.
	ConditionTypeSwitch ConditionType = "switch"
)

type Condition struct {
	Default     bool                   `yaml:"default"`
	Name        string                 `yaml:"name"`
	Description string                 `yaml:"description"`
	Type        ConditionType          `yaml:"type"`
	Check       string                 `yaml:"check"`
	True        *Decision              `yaml:"true"`
	False       *Decision              `yaml:"false"`
	Cases       map[string]*SwitchCase `yaml:"cases"`
}

// IsBool returns true if the condition is a standard binary (true/false) condition.
// An empty Type is treated as bool (the default).
func (c *Condition) IsBool() bool {
	return c.Type == ConditionTypeBool || c.Type == ""
}

// IsSwitch returns true if the condition is a switch (multi-value branching) condition.
func (c *Condition) IsSwitch() bool {
	return c.Type == ConditionTypeSwitch
}

type Decision struct {
	Name        string `yaml:"-"`
	Description string `yaml:"description"`
	Action      string `yaml:"action"`
	Next        string `yaml:"next"`
	Terminate   bool   `yaml:"terminate"`
	Value       bool   `yaml:"-"`
}

// SwitchCase represents one branch of a switch condition.
type SwitchCase struct {
	Name        string `yaml:"-"` // conditionName_case_caseKey, set during UnmarshalYAML
	CaseKey     string `yaml:"-"` // the literal YAML map key, set during UnmarshalYAML
	Description string `yaml:"description"`
	Action      string `yaml:"action"`
	Next        string `yaml:"next"`
	Terminate   bool   `yaml:"terminate"`
}

func (sc *SwitchCase) UnmarshalYAML(unmarshal func(any) error) error {
	type switchCase SwitchCase
	var raw switchCase
	if err := unmarshal(&raw); err != nil {
		return err
	}
	if raw.Next != "" && raw.Terminate {
		return errors.New("next and terminate cannot be used together")
	}
	*sc = SwitchCase(raw)
	return nil
}

// conditionCheckFuncName generates the deterministic JS variable name for a condition's check function.
func conditionCheckFuncName(conditionName string) string {
	return conditionName + "_check"
}

// decisionActionFuncName generates the deterministic JS variable name for a decision's action function.
func decisionActionFuncName(conditionName string, branch bool) string {
	if branch {
		return conditionName + "_true"
	}
	return conditionName + "_false"
}

// switchCaseActionFuncName generates the deterministic JS variable name for a switch case's action function.
// The caseKey is sanitized to ensure it forms a valid JavaScript identifier.
func switchCaseActionFuncName(conditionName, caseKey string) string {
	return conditionName + "_case_" + sanitizeJSIdentifier(caseKey)
}

// sanitizeJSIdentifier replaces any characters that are not valid in a
// JavaScript identifier (letters, digits, underscore, $) with underscores.
func sanitizeJSIdentifier(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '$' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// switchCaseToDecision adapts a SwitchCase to a Decision so it can be passed to runAction.
func switchCaseToDecision(sc *SwitchCase) *Decision {
	return &Decision{
		Name:        sc.Name,
		Description: sc.Description,
		Action:      sc.Action,
		Next:        sc.Next,
		Terminate:   sc.Terminate,
	}
}

func (cr *Decision) UnmarshalYAML(unmarshal func(any) error) error {
	type decision Decision // we need to create an intermediate type to avoid infinite recursion
	var dsn decision
	if err := unmarshal(&dsn); err != nil {
		return err
	}

	if dsn.Next != "" && dsn.Terminate {
		return errors.New("next and terminate cannot be used together")
	}

	*cr = Decision(dsn)
	return nil
}

// defaultMaxConditionEvaluations limits how many times a run may evaluate any one condition.
// The number of conditions is finite, so rules that never end always reach the limit.
const defaultMaxConditionEvaluations = 10_000

// evaluationLimitError reports that a run was about to evaluate a condition more often than allowed.
type evaluationLimitError struct {
	conditionName string
	limit         int
	path          string
}

func (e *evaluationLimitError) Error() string {
	return fmt.Sprintf("condition '%s' exceeded the limit of %d evaluations (path: %s)", e.conditionName, e.limit, e.path)
}

// pathEnd is how many conditions are kept from each end of the path of a run.
const pathEnd = 5

// conditionPath records the conditions evaluated by a run. Only both ends of the path are
// kept, so its size does not depend on the length of the run.
type conditionPath struct {
	first []string // the first conditions, at most pathEnd
	last  []string // the latest conditions that are not in first, at most pathEnd
	count int      // number of conditions evaluated
}

func (p *conditionPath) add(name string) {
	p.count++
	if len(p.first) < pathEnd {
		p.first = append(p.first, name)
		return
	}
	if len(p.last) == pathEnd {
		copy(p.last, p.last[1:])
		p.last = p.last[:pathEnd-1]
	}
	p.last = append(p.last, name)
}

// String returns the path, e.g. "a -> b -> c", with "..." in place of omitted conditions.
func (p *conditionPath) String() string {
	names := slices.Clone(p.first)
	if p.count > 2*pathEnd {
		names = append(names, "...")
	}
	return formatCyclePath(append(names, p.last...))
}

// runState holds the state of a single run. It is allocated per call and never
// stored on RulesRunner, ensuring goroutine-safety.
type runState struct {
	limit       int             // maximum evaluations of any one condition; 0 means the default
	tc          *traceCollector // nil when tracing is off
	path        conditionPath   // conditions evaluated so far
	evaluations map[string]int  // number of evaluations by condition name
}

func (st *runState) maxEvaluations() int {
	if st.limit == 0 {
		return defaultMaxConditionEvaluations
	}
	return st.limit
}

// runCondition runs a condition and then every condition that follows from it, one after
// another. st may be nil; when st.tc is non-nil a TraceEntry is appended for every condition
// that is evaluated.
func (runner *RulesRunner[Context]) runCondition(vm *goja.Runtime, rules *Rules, condition *Condition, st *runState) error {
	if st == nil {
		st = &runState{}
	}
	if st.evaluations == nil {
		st.evaluations = make(map[string]int)
	}

	for {
		st.path.add(condition.Name)
		st.evaluations[condition.Name]++

		next, err := runner.evaluateCondition(vm, rules, condition, st.tc)
		if err == nil && next != nil && st.evaluations[next.Name] >= st.maxEvaluations() {
			err = &evaluationLimitError{conditionName: next.Name, limit: st.maxEvaluations(), path: st.path.String()}
		}
		if err != nil {
			if st.tc != nil {
				// The latest entry belongs to the condition that has just been evaluated.
				st.tc.entries[len(st.tc.entries)-1].Error = err
			}
			if _, isLimit := err.(*evaluationLimitError); isLimit || st.path.count == 1 {
				return err
			}
			return fmt.Errorf("error while evaluating condition '%s' (path: %s): %w", condition.Name, st.path.String(), err)
		}
		if next == nil {
			return nil
		}

		runner.decisionCallback("Moving to next condition:[%s]", next.Name)
		condition = next
	}
}

// evaluateCondition runs the check and the matching action of a single condition. It returns
// the condition to evaluate next, or nil if the run ends here. tc may be nil.
func (runner *RulesRunner[Context]) evaluateCondition(vm *goja.Runtime, rules *Rules, condition *Condition, tc *traceCollector) (*Condition, error) {
	runner.decisionCallback("Evaluating condition: [%s] %s", condition.Name, condition.Description)

	// Add the trace entry before evaluating the check so that it exists even if the check fails.
	var slotIdx int
	var checkStart time.Time
	if tc != nil {
		slotIdx = len(tc.entries)
		tc.entries = append(tc.entries, TraceEntry{
			ConditionName: condition.Name,
			Description:   condition.Description,
		})
		checkStart = time.Now()
	}

	// Evaluate the check function.
	funcName := conditionCheckFuncName(condition.Name)
	checkFunc, ok := goja.AssertFunction(vm.Get(funcName))
	if !ok {
		if tc != nil {
			tc.entries[slotIdx].Duration = time.Since(checkStart)
		}
		return nil, fmt.Errorf("check function not found: %s", funcName)
	}
	checkResult, err := checkFunc(goja.Undefined())

	var checkDuration time.Duration
	if tc != nil {
		checkDuration = time.Since(checkStart)
	}

	if err != nil {
		if tc != nil {
			tc.entries[slotIdx].Duration = checkDuration
		}
		return nil, fmt.Errorf("error evaluating check function %s: %w", funcName, err)
	}

	// ── DISPATCH BY CONDITION TYPE ───────────────────────────────────────────
	switch {
	case condition.IsSwitch():
		return runner.runSwitchCondition(vm, rules, condition, checkResult, checkDuration, tc, slotIdx)

	case condition.IsBool():
		return runner.runBoolCondition(vm, rules, condition, checkResult, checkDuration, tc, slotIdx)

	default:
		return nil, fmt.Errorf("unsupported condition type '%s' on condition '%s'", condition.Type, condition.Name)
	}
}

// runSwitchCondition handles the multi-value branching path after a check function returns a string key.
func (runner *RulesRunner[Context]) runSwitchCondition(vm *goja.Runtime, rules *Rules, condition *Condition, checkResult goja.Value, checkDuration time.Duration, tc *traceCollector, slotIdx int) (*Condition, error) {
	// Converting an object to a string runs its JS toString, which may throw.
	var caseKey string
	if ex := vm.Try(func() { caseKey = checkResult.String() }); ex != nil {
		if tc != nil {
			tc.entries[slotIdx].Duration = checkDuration
		}
		return nil, fmt.Errorf("error evaluating check function %s: %w", conditionCheckFuncName(condition.Name), ex)
	}
	runner.decisionCallback("Switch condition [%s] evaluated to [%s]", condition.Name, caseKey)

	sc := condition.Cases[caseKey]
	if sc == nil {
		runner.decisionCallback("No matching case [%s] for [%s], falling back to default", caseKey, condition.Name)
		sc = condition.Cases["default"]
	}

	if sc == nil {
		runner.decisionCallback("No default for [%s], terminating", condition.Name)
		if tc != nil {
			tc.entries[slotIdx].SwitchResult = caseKey
			tc.entries[slotIdx].Terminated = true
			tc.entries[slotIdx].Duration = checkDuration
		}
		return nil, nil
	}

	decision := switchCaseToDecision(sc)
	if tc != nil {
		tc.entries[slotIdx].SwitchResult = caseKey
		tc.entries[slotIdx].HasAction = decision.Action != ""
		tc.entries[slotIdx].NextCondition = decision.Next
		tc.entries[slotIdx].Terminated = decision.Terminate
	}

	var actionDuration time.Duration
	var actionDurationPtr *time.Duration
	if tc != nil {
		actionDurationPtr = &actionDuration
	}

	var next *Condition
	err := runner.runAction(vm, rules, decision, &next, actionDurationPtr)
	if tc != nil {
		tc.entries[slotIdx].Duration = checkDuration + actionDuration
	}
	return next, err
}

// runBoolCondition handles the standard true/false branching path after a check function returns a boolean.
func (runner *RulesRunner[Context]) runBoolCondition(vm *goja.Runtime, rules *Rules, condition *Condition, checkResult goja.Value, checkDuration time.Duration, tc *traceCollector, slotIdx int) (*Condition, error) {
	result := checkResult.ToBoolean()

	var decision *Decision
	if result {
		runner.decisionCallback("Condition [%s] evaluated to [true]", condition.Name)
		decision = condition.True
	} else {
		runner.decisionCallback("Condition [%s] evaluated to [false]", condition.Name)
		decision = condition.False
	}

	if decision == nil {
		runner.decisionCallback("No action or next condition defined, terminating")
		if tc != nil {
			tc.entries[slotIdx].Result = result
			tc.entries[slotIdx].Terminated = true
			tc.entries[slotIdx].Duration = checkDuration
		}
		return nil, nil
	}

	// Pre-fill the trace fields that are known from the Decision struct before
	// running the action. These are set regardless of whether the action or
	// later conditions fail.
	if tc != nil {
		tc.entries[slotIdx].Result = result
		tc.entries[slotIdx].HasAction = decision.Action != ""
		tc.entries[slotIdx].NextCondition = decision.Next
		tc.entries[slotIdx].Terminated = decision.Terminate
	}

	// actionDuration captures only the wall-clock time of the direct action
	// for this condition (not the entire downstream chain).
	var actionDuration time.Duration
	var actionDurationPtr *time.Duration
	if tc != nil {
		actionDurationPtr = &actionDuration
	}

	var next *Condition
	err := runner.runAction(vm, rules, decision, &next, actionDurationPtr)
	if tc != nil {
		tc.entries[slotIdx].Duration = checkDuration + actionDuration
	}
	return next, err
}

// runAction runs the branch action (if any) and then looks up the next condition (if any).
// next, when non-nil, receives the condition to evaluate next; it is left as is if there is
// none. actionDuration, when non-nil, receives the wall-clock time spent executing the
// action function.
func (runner *RulesRunner[Context]) runAction(vm *goja.Runtime, rules *Rules, result *Decision, next **Condition, actionDuration *time.Duration) error {
	if result.Action != "" {
		runner.decisionCallback("Running action: [%s] %s", result.Name, result.Description)
		actionFunc, ok := goja.AssertFunction(vm.Get(result.Name))
		if !ok {
			return fmt.Errorf("action function not found: %s", result.Name)
		}

		var actionStart time.Time
		if actionDuration != nil {
			actionStart = time.Now()
		}

		_, err := actionFunc(goja.Undefined())

		if actionDuration != nil {
			*actionDuration = time.Since(actionStart)
		}

		if err != nil {
			return fmt.Errorf("error running action: %w", err)
		}
	}

	if result.Next != "" {
		nextCondition, err := findConditionByName(rules, result.Next)
		if err != nil {
			return fmt.Errorf("unexpected error: condition '%s' not found", result.Next)
		}
		if next != nil {
			*next = nextCondition
		}
		return nil
	}

	if result.Terminate {
		runner.decisionCallback("Terminating")
		return nil
	}

	return nil
}

func findConditionByName(rule *Rules, name string) (*Condition, error) {
	if condition, ok := rule.Conditions[name]; ok {
		return &condition, nil
	}

	return nil, fmt.Errorf("Condition not found: %s", name)
}
