package session

import "context"

// Approval describes a single native request. Only the adapter owns the
// original parameters; browser decisions must never supply additional rights.
type Approval struct {
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	Detail         string `json:"detail"`
	Cwd            string `json:"cwd"`
	Reason         string `json:"reason"`
	AllowTurn      bool   `json:"allowTurn"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
}

type approvalKey struct{}
type approvalHandler func(context.Context, Event, Approval) string

func WithApprovalHandler(ctx context.Context, fn func(context.Context, Event, Approval) string) context.Context {
	return context.WithValue(ctx, approvalKey{}, approvalHandler(fn))
}

func ApprovalsEnabled(ctx context.Context) bool {
	fn, _ := ctx.Value(approvalKey{}).(approvalHandler)
	return fn != nil
}

// AskApproval must be called synchronously on the adapter's event emitter.
func AskApproval(ctx context.Context, event Event, approval Approval) string {
	fn, _ := ctx.Value(approvalKey{}).(approvalHandler)
	if fn != nil && ctx.Err() == nil {
		decision := fn(ctx, event, approval)
		if ctx.Err() == nil && (decision == "accept" || (decision == "turn" && approval.AllowTurn)) {
			return decision
		}
	}
	return "decline"
}
