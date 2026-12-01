package yabre

import (
	"errors"
	"fmt"

	"github.com/dop251/goja"
)

type RulesRunner[Context any] struct {
	Rules         *Rules
	Context       *Context
	debugCallback func(...any)
	goFunctions   map[string]func(...any) (any, error)
	// callback to be called when a decision is made
	decisionCallback func(msg string, args ...any)
	// maximum number of evaluations of any one condition per run; 0 means the default
	maxConditionEvaluations int
}

type WithOption[Context any] func(*RulesRunner[Context]) error

// WithDebugCallback sets the DebugCallback option
func WithDebugCallback[Context any](callback func(...any)) WithOption[Context] {
	return func(runner *RulesRunner[Context]) error {
		runner.debugCallback = callback
		return nil
	}
}

func WithGoFunction[Context any](name string, f any) WithOption[Context] {
	return func(runner *RulesRunner[Context]) error {
		if runner.goFunctions == nil {
			runner.goFunctions = make(map[string]func(...any) (any, error))
		}

		var fn func(...any) (any, error)

		// if the function is NOT of expected signature `func(...any) (any, error)` then wrap it
		dontWrap, err := checkVariadicAnySignature(f)
		if err != nil {
			return fmt.Errorf("invalid go function signature: %w", err)
		} else if !dontWrap {
			fn = goFuncWrapper(f)
		} else {
			variadicFn := f.(func(...any) (any, error))
			fn = func(args ...any) (res any, err error) {
				defer recoverGoPanic(&err)
				return variadicFn(args...)
			}
		}

		runner.goFunctions[name] = fn
		return nil
	}
}

func WithDecisionCallback[Context any](callback func(msg string, args ...any)) WithOption[Context] {
	return func(runner *RulesRunner[Context]) error {
		runner.decisionCallback = callback
		return nil
	}
}

// WithMaxConditionEvaluations sets how many times a single run may evaluate any one condition
// before it fails with an error, which protects against rules that never end. Each condition
// is counted separately. The limit must be at least 1. The default is 10,000.
func WithMaxConditionEvaluations[Context any](limit int) WithOption[Context] {
	return func(runner *RulesRunner[Context]) error {
		if limit < 1 {
			return fmt.Errorf("max condition evaluations must be at least 1, got %d", limit)
		}
		runner.maxConditionEvaluations = limit
		return nil
	}
}

func NewRulesRunnerFromLibrary[Context any](
	library *RulesLibrary,
	rulesName string,
	context *Context,
	options ...WithOption[Context],
) (*RulesRunner[Context], error) {
	// Load rules and their dependencies from library
	rules, err := library.LoadRules(rulesName)
	if err != nil {
		return nil, fmt.Errorf("failed to load rules: %w", err)
	}

	runner := &RulesRunner[Context]{
		Context:          context,
		Rules:            rules,
		decisionCallback: func(msg string, args ...any) {},
	}

	// Execute options
	for _, op := range options {
		if err := op(runner); err != nil {
			return nil, err
		}
	}

	return runner, nil
}

func (rr *RulesRunner[Context]) RunRules(context *Context, startCondition *Condition) (*Context, error) {
	ctx, _, err := rr.executeRules(context, startCondition, nil)
	return ctx, err
}

// RunRulesWithTrace executes the rule set identically to RunRules but also
// returns a []TraceEntry that records every condition evaluation in chronological
// order. Each entry captures the condition name, description, check result,
// whether an action ran, the next condition name, termination flag, the
// wall-clock duration for that condition's check + direct action, and any error.
//
// Because the traceCollector is allocated per call and never stored on the
// runner, concurrent calls are safe.
func (rr *RulesRunner[Context]) RunRulesWithTrace(context *Context, startCondition *Condition) (*Context, []TraceEntry, error) {
	tc := &traceCollector{}
	ctx, trace, err := rr.executeRules(context, startCondition, tc)
	return ctx, trace, err
}

// executeRules is the shared implementation for RunRules and RunRulesWithTrace.
// When tc is nil, no tracing overhead is incurred.
func (rr *RulesRunner[Context]) executeRules(context *Context, startCondition *Condition, tc *traceCollector) (*Context, []TraceEntry, error) {
	if context == nil {
		return nil, nil, errors.New("context must not be nil")
	}

	if rr.decisionCallback == nil {
		// Use a copy: the runner may be shared by concurrent calls.
		withCallback := *rr
		withCallback.decisionCallback = func(string, ...any) {}
		rr = &withCallback
	}

	rules := rr.Rules
	vm := goja.New()

	// Add context to vm
	vm.Set("context", *context)

	// Add debug function to vm (always inject so JS code can call debug() without error)
	if rr.debugCallback != nil {
		vm.Set("debug", func(args ...any) (err error) {
			defer recoverGoPanic(&err)
			rr.debugCallback(args...)
			return nil
		})
	} else {
		vm.Set("debug", func(...any) {})
	}

	// Add go functions to vm
	if rr.goFunctions != nil {
		for name, f := range rr.goFunctions {
			vm.Set(name, f)
		}
	}

	// Add all js functions to the vm
	err := rr.addJsFunctions(vm)
	if err != nil {
		return nil, nil, err
	}

	if startCondition == nil {
		startCondition = rules.DefaultCondition
	}

	if startCondition == nil && rules.DefaultCondition == nil {
		return nil, nil, fmt.Errorf("no default condition found")
	}

	// Start running the conditions from the first condition
	err = rr.runCondition(vm, rules, startCondition, &runState{limit: rr.maxConditionEvaluations, tc: tc})

	// Get the updated context. JS may have replaced it with an incompatible value,
	// in which case the caller's context is left as is.
	updated, ctxErr := exportContext[Context](vm)
	if ctxErr == nil {
		*context = updated
	} else if err == nil {
		err = ctxErr
	}

	var entries []TraceEntry
	if tc != nil {
		entries = tc.entries
	}

	return context, entries, err
}

// exportContext reads the context variable from the vm and converts it back to its Go type.
func exportContext[Context any](vm *goja.Runtime) (Context, error) {
	var updated Context
	var exported any
	if ex := vm.Try(func() { exported = vm.Get("context").ToObject(vm).Export() }); ex != nil {
		return updated, fmt.Errorf("error reading updated context: %w", ex)
	}
	updated, ok := exported.(Context)
	if !ok {
		return updated, fmt.Errorf("context was replaced with an incompatible value of type %T", exported)
	}
	return updated, nil
}
