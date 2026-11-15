package knowledge

import "fmt"

// userError is a failure the user can act on; its message is shown to them as is.
// Any other error is reported as a generic failure and logged.
type userError struct {
	message, code string
	params        map[string]any
}

func (e *userError) Error() string { return e.message }

func userErrorf(format string, args ...any) error {
	return &userError{message: fmt.Sprintf(format, args...)}
}

// userErrorCode is userErrorf with a stable code ("knowledge.<name>"). The import response carries
// it per file so the console can translate the reason; errors without a code keep their text.
func userErrorCode(code, format string, args ...any) error {
	return &userError{message: fmt.Sprintf(format, args...), code: code}
}
