package session

import "context"

// Activity is a public summary. Adapters construct labels from known actions,
// never from reasoning, command arguments, raw tool input or output.
type Activity struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	DurationMS int64  `json:"durationMs,omitempty"`
}

type activityKey struct{}

func WithActivity(ctx context.Context) context.Context {
	return context.WithValue(ctx, activityKey{}, true)
}
func ActivityEnabled(ctx context.Context) bool {
	enabled, _ := ctx.Value(activityKey{}).(bool)
	return enabled
}
