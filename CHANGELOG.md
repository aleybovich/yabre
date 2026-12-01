Changelog

[0.11.0]
- Added: `WithMaxConditionEvaluations` option — sets how many times a single run may evaluate any one condition (default 10,000)
- Added: Regression tests and workflow definitions in `testdata/regressions`
- Changed: A run that evaluates any one condition more often than the limit now returns an error; loops that evaluate a condition more than 10,000 times need a higher limit
- Changed: Go functions declared to return only `error` now throw a non-nil error into JavaScript instead of silently dropping it
- Changed: In execution traces, only the condition where an error occurred has `Error` set; conditions earlier in the chain no longer carry it
- Changed: Native stack location in errors from `func(...any) (any, error)` functions now names yabre's wrapper instead of the registered function
- Changed: Conditions are evaluated in a loop instead of recursively, so the length of a run is not limited by the Go stack
- Changed: Errors name the failing condition and the path to it once, instead of one "error while evaluating condition" per condition; paths longer than 10 conditions show the first and last 5
- Fixed: Cyclic rules no longer crash the process with a stack overflow
- Fixed: Replacing `context` in JavaScript with an incompatible value, `null` or `undefined` now returns an error instead of panicking; the caller's context is left unchanged
- Fixed: A switch check result whose `toString` throws now returns an error instead of panicking
- Fixed: Panics in `func(...any) (any, error)` functions and in the debug callback are converted to errors
- Fixed: A nil context and a nil function passed to `WithGoFunction` now return an error instead of panicking
- Fixed: A nil decision callback and a directly built `RulesRunner` no longer panic
- Fixed: Unsupported condition types now record their error in the execution trace
- Fixed: Validation reports a circular condition dependency once, with its full path (e.g. `a -> b -> a`), instead of once per condition in the cycle
- Fixed: Errors raised deep in a long condition chain no longer use memory that grows with the chain length

[0.10.1]
- Changed: Updated Go to 1.27.3 and updated dependencies

[0.10.0]
- Added: Switch conditions (`type: switch`) for multi-value branching — check functions return a string and execution branches based on matching case keys

[0.9.1]
- Added: `RunRulesWithTrace` method — returns a `[]TraceEntry` recording every condition evaluation in chronological order (condition name, description, check result, action ran, next condition, terminated, duration, error)
- Added: Comprehensive trace tests covering chained conditions, multi-level rulesets, concurrency, error paths, and coexistence with `WithDecisionCallback`

[0.9.0]
- Added: library validation on load - detects circular dependencies, dangling `next` references, and unreachable conditions
- Added: Rule set caching in `RulesLibrary` — all YAML files are parsed once at init, no filesystem access after library construction
- Removed: `NewRulesRunnerFromYaml` (deprecated since v0.7.0)

[0.8.1]
- Fixed: `goFuncWrapper` now properly handles nil arguments without panic
- Fixed: `goFuncWrapper` now recovers from panics and converts them to errors
- Added: Comprehensive unit tests for `condition.go` (15 test functions)
- Added: Comprehensive unit tests for `rules.go` (12 test functions)
- Added: Additional unit tests for `func_wrapper.go` covering edge cases (7 new test cases)
- Added: Comprehensive edge case tests for the business rules engine in `runner_edge_cases_test.go`
- Improved: Test coverage for variadic functions, nil handling, panic recovery, and complex type conversions
- Improved: Test coverage for various rule engine scenarios including circular references, error propagation, concurrent execution, and performance with large datasets

[0.8.0]
- Support for modular rule sets through a library system
- Ability to organize rules across multiple files with dependencies

[0.7.0]
- Changed: hnhanced `WithGoFunction` with support of any function signature; `goFuncWrapper` is now internal which is a breaking change

[0.6.0]
- Added: `GoFuncWrapper` wrapper function that allows extending BRE with strongly typed functions
- Changed: updated README to reflect the improvement

[0.5.0]
- Added: custom reusable js functions maybe defined in `scripts` section of a rules yaml file
- Changed: injectable debug function arguments from `(context, interface{})` to `(...interface{})`
- Changed: updated unit tests

[0.4.0]
- Changed: fixed module name

[0.3.0]
- Changed: Rules runner constructor accepts yaml byte array instead of yaml file name
- Changed: Updated README to include a section about Mermaid conversion functionality
- Changed: more verbose decision callbacks

[0.2.0]
- Added: `ExportMermaid` function accepts business rules in YAML and returns Mermaid code to display the rules in a flow disagram
- Added: `WithDecisionCallback` option in RulesRunner constructor; when provided, used to receive the decision steps from rules engine; to be used for rules troubleshooting or audit 
- Added: support for anonymous or custom named javascript functions 
- Changed: code refactoring/cleanup

[0.1.0] 
- Added: business rules engine