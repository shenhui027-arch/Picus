package pages

import "slices"

// The renderer is supplied only by the converter, never decoded from a document
// or Source.Result. Only the resolved block carries it into a persisted snapshot.
type frozenTableFigure struct {
	columns []Column
	rows    int
	display map[string]any
	binding map[string]any
}

func (s *Source) SetFrozenTableFigure(columns []Column, rows int, display, binding map[string]any) {
	if display != nil || binding != nil {
		s.figure = &frozenTableFigure{slices.Clone(columns), rows, display, binding}
	}
}
