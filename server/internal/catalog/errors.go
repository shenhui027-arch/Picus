package catalog

import (
	"errors"
	"strings"
)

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

// PublishError is a refusal from Publish that the API passes on as it is.
type PublishError struct {
	Status        int
	Code, Message string
	Params        map[string]any
}

func (e *PublishError) Error() string { return e.Message }

type publishFailure struct{ error }

func (e publishFailure) Unwrap() error { return e.error }

// IsPublishFailure reports whether publishing the active catalog failed.
func IsPublishFailure(err error) bool {
	var failure publishFailure
	return errors.As(err, &failure)
}

// Warning marks a site problem that is accepted as written but worth telling the site about,
// such as a threshold that makes the platform drop what the Edge reports. It never stops a check
// or a start.
type Warning struct{ Err error }

func (w Warning) Error() string { return w.Err.Error() }
func (w Warning) Unwrap() error { return w.Err }

// Warn wraps err as a Warning; nil stays nil.
func Warn(err error) error {
	if err == nil {
		return nil
	}
	return Warning{Err: err}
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

// SplitIssues separates warnings from errors without losing individual locations.
func SplitIssues(err error) (problems, warnings Errors) {
	var visit func(error)
	visit = func(err error) {
		if err == nil {
			return
		}
		for current := err; current != nil; current = errors.Unwrap(current) {
			switch cause := current.(type) {
			case Warning, *Warning:
				warnings.Add(err)
				return
			case interface{ Unwrap() []error }:
				for _, issue := range cause.Unwrap() {
					visit(issue)
				}
				return
			}
		}
		problems.Add(err)
	}
	visit(err)
	return problems, warnings
}
