package exec

// RegisterBuiltins wires the engine's first-party executors into a
// Registry. Sprint 4 ships three; Sprint 5+ adds more node types (the
// ai.* family in Sprint 8, action.template in Sprint 11) by adding
// further Register calls here or in sibling builtins files.
//
// The trigger.manual executor is constructed with the run's invocation
// payload so each Run starts with a fresh registry — see the runner in
// internal/exec/runner.go (S04-08).
func RegisterBuiltins(r *Registry, triggerPayload any) {
	r.Register("trigger.manual", NewTriggerManual(triggerPayload))
	r.Register("trigger.webhook", NewTriggerWebhook())
	r.Register("action.http", NewActionHTTP(nil))
	r.Register("action.transform", NewActionTransform())
	r.Register("action.delay", NewActionDelay())
	r.Register("action.template", NewActionTemplate())
}
