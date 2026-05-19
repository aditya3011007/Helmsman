package exec

import "context"

// TriggerManual is the executor for the `trigger.manual` node type. A
// manual trigger has no upstream work to perform; it exists so the
// graph has a root node and so the caller's invocation payload is
// available to downstream nodes as `{{<triggerNodeID>.payload}}`.
//
// The payload originates from the CLI (`engine run --input ...`) or,
// in later sprints, from the gateway's POST /workflows/:id/run body.
// It's threaded onto every TriggerManual executor through the
// constructor — the runner builds a per-run executor instance with the
// run's payload bound at the moment the run starts.
type TriggerManual struct {
	Payload any
}

// NewTriggerManual returns a TriggerManual with the supplied payload.
// Pass nil for an empty trigger (downstream sees `payload: null`).
func NewTriggerManual(payload any) *TriggerManual {
	return &TriggerManual{Payload: payload}
}

// Execute returns the bound payload under the `payload` key. The trigger
// node has no upstream parents — inputs is always empty.
func (t *TriggerManual) Execute(_ context.Context, _ NodeView, _ Inputs) (Output, error) {
	return Output{"payload": t.Payload}, nil
}
