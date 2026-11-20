package alertmanager

import "net/http"

// Coverage tells how many members of the cluster answered a request. Members of an Alertmanager
// cluster catch up with each other by gossip, so what the members that answered do not hold may
// still be held by one that did not.
type Coverage struct {
	Members  int // members asked
	Answered int // members that gave an answer
}

// Complete reports whether every member answered: only then is what none of them holds truly absent.
func (c Coverage) Complete() bool { return c.Answered == c.Members }

// tally sums up the members' outcomes of one request: answers, "not found" answers, and failures.
type tally struct {
	Coverage
	ok, notFound int
	errs         []error
}

// add records one member's outcome. notFoundAnswers counts a 404 as that member's answer ("I do not
// have it"); otherwise a 404 is a failure like any other.
func (t *tally) add(status int, err error, notFoundAnswers bool) {
	t.Members++
	switch {
	case err == nil:
		t.ok++
		t.Answered++
	case notFoundAnswers && status == http.StatusNotFound:
		t.notFound++
		t.Answered++
	default:
		t.errs = append(t.errs, err)
	}
}
