package knowledge

import "fmt"

// userError is a failure the user can act on; its message is shown to them as is.
// Any other error is reported as a generic failure and logged.
type userError struct{ message string }

func (e *userError) Error() string { return e.message }

func userErrorf(format string, args ...any) error {
	return &userError{message: fmt.Sprintf(format, args...)}
}
