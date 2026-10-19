package cas

import "context"

type commitCheckKey struct{}

// WithCommitCheck returns ctx carrying check. A store write made with that
// context runs check after staging and path admission, immediately before
// each actual replace or its fallback, and replaces nothing when check
// fails.
func WithCommitCheck(ctx context.Context, check func() error) context.Context {
	if check == nil {
		return ctx
	}
	return context.WithValue(ctx, commitCheckKey{}, check)
}

func commitCheckFrom(ctx context.Context) func() error {
	check, _ := ctx.Value(commitCheckKey{}).(func() error)
	return check
}

// This error is a definite refusal before replacement, even if its cause
// looks like a transient filesystem error.
type commitCheckFailure struct{ error }

func (e *commitCheckFailure) Unwrap() error { return e.error }

func checkCommit(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	check := commitCheckFrom(ctx)
	if check == nil {
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return &commitCheckFailure{err}
	}
	if err := check(); err != nil {
		return &commitCheckFailure{err}
	}
	if err := ctx.Err(); err != nil {
		return &commitCheckFailure{err}
	}
	return nil
}
