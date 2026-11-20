package catalog

import "strings"

// FieldError locates a problem in a file, a configuration path, or both.
type FieldError struct {
	File    string
	Path    string
	Message string
}

func (e FieldError) Error() string {
	switch {
	case e.File != "" && e.Path != "":
		return e.File + ":" + e.Path + " " + e.Message
	case e.File != "":
		return e.File + "：" + e.Message
	case e.Path != "":
		return e.Path + " " + e.Message
	default:
		return e.Message
	}
}

// Errors collects independent catalog problems in encounter order.
type Errors []error

func (e *Errors) Add(err error) {
	switch err := err.(type) {
	case nil:
	case Errors:
		*e = append(*e, err...)
	default:
		*e = append(*e, err)
	}
}

// Err returns nil when no problems were collected.
func (e Errors) Err() error {
	if len(e) == 0 {
		return nil
	}
	return e
}

func (e Errors) Error() string {
	messages := make([]string, 0, len(e))
	for _, err := range e {
		messages = append(messages, err.Error())
	}
	return strings.Join(messages, "；")
}

func (e Errors) Unwrap() []error { return []error(e) }
