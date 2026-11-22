package skillclient

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

type Style int

const (
	StyleTable Style = iota
	StyleVertical
	StyleBatch
	StyleBatchNoHeader
	StyleExpanded
	StyleAligned
	StyleUnaligned
	StyleUnalignedTuples
	styleAlignedTuples
)

func WriteTable(out io.Writer, cols []string, rows [][]string) error {
	return writeRows(out, cols, rows, StyleTable)
}

func WriteVertical(out io.Writer, cols []string, rows [][]string) error {
	return writeRows(out, cols, rows, StyleVertical)
}

func WriteBatch(out io.Writer, cols []string, rows [][]string, header bool) error {
	style := StyleBatchNoHeader
	if header {
		style = StyleBatch
	}
	return writeRows(out, cols, rows, style)
}

func WriteExpanded(out io.Writer, cols []string, rows [][]string) error {
	return writeRows(out, cols, rows, StyleExpanded)
}

func WriteAligned(out io.Writer, cols []string, rows [][]string) error {
	return writeRows(out, cols, rows, StyleAligned)
}

func WriteUnaligned(out io.Writer, cols []string, rows [][]string, header bool) error {
	style := StyleUnalignedTuples
	if header {
		style = StyleUnaligned
	}
	return writeRows(out, cols, rows, style)
}

func writeRows(out io.Writer, cols []string, rows [][]string, style Style) error {
	writer := rowWriter{out: out, cols: cols, style: style}
	for _, row := range rows {
		if err := writer.add(row); err != nil {
			return err
		}
	}
	return writer.done()
}

// rowWriter streams independent rows. Table styles need column widths, so buffer only as
// many rows as could fit in a bounded output and flush as soon as it will truncate.
type rowWriter struct {
	out        io.Writer
	cols       []string
	style      Style
	count      int
	size       int
	rows       [][]string
	limit      int
	maskSQL    bool
	shortenSQL bool
}

var batchEscape = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\t", "\\t")

func (w *rowWriter) line(s string) error {
	return finishOutput(w.out, []byte(s+"\n"))
}

func (w *rowWriter) add(row []string) error {
	if w.maskSQL {
		maskSQLRow(w.cols, row, w.shortenSQL)
	}
	if err := w.writeRow(row); err != nil {
		return err
	}
	if w.limit > 0 && w.count == w.limit {
		// Do not ask the driver for row N+1 just to discover whether it exists.
		if err := w.done(); err != nil {
			return err
		}
		return truncateRows(w.out, w.limit)
	}
	return nil
}

func (w *rowWriter) writeRow(row []string) error {
	w.count++
	switch w.style {
	case StyleTable, StyleAligned, styleAlignedTuples:
		w.rows = append(w.rows, row)
		w.size += 1 + max(0, len(row)-1)
		for _, cell := range row {
			w.size += len(cell)
		}
		if out, ok := w.out.(interface{ Remaining() int }); ok && w.size > out.Remaining() {
			return w.done()
		}
		return nil
	case StyleVertical, StyleExpanded:
		width := 0
		for _, col := range w.cols {
			width = max(width, utf8.RuneCountInString(col))
		}
		if w.style == StyleVertical {
			if err := w.line(fmt.Sprintf("*************************** %d. row ***************************", w.count)); err != nil {
				return err
			}
		} else if err := w.line(fmt.Sprintf("-[ RECORD %d ]-+-----", w.count)); err != nil {
			return err
		}
		for i, col := range w.cols {
			value := row[i]
			if w.style == StyleVertical {
				if err := w.line(pad(col, width, true) + ": " + value); err != nil {
					return err
				}
			} else if err := w.line(pad(col, width, false) + " | " + value); err != nil {
				return err
			}
		}
		return nil
	}
	separator := "|"
	if w.style == StyleBatch || w.style == StyleBatchNoHeader {
		separator = "\t"
	}
	if w.count == 1 && (w.style == StyleBatch || w.style == StyleUnaligned) {
		if err := w.line(strings.Join(w.cols, separator)); err != nil {
			return err
		}
	}
	if separator == "\t" {
		row = append([]string(nil), row...)
		for i, cell := range row {
			row[i] = batchEscape.Replace(cell)
		}
	}
	return w.line(strings.Join(row, separator))
}

func markTruncated(out io.Writer) {
	if w, ok := out.(interface{ MarkTruncated() }); ok {
		w.MarkTruncated()
	}
}

func truncateRows(out io.Writer, limit int) error {
	markTruncated(out)
	if err := finishOutput(out, fmt.Appendf(nil, "…（已截断，只显示前 %d 行）\n", limit)); err != nil {
		return err
	}
	return ErrOutputFull
}

func pad(s string, width int, right bool) string {
	padding := strings.Repeat(" ", max(0, width-utf8.RuneCountInString(s)))
	if right {
		return padding + s
	}
	return s + padding
}

func (w *rowWriter) done() error {
	if w.count == 0 {
		return nil
	}
	if w.style == StyleUnaligned {
		return w.rowCount()
	}
	if w.style != StyleTable && w.style != StyleAligned && w.style != styleAlignedTuples {
		return nil
	}
	widths := make([]int, len(w.cols))
	if w.style != styleAlignedTuples {
		for i, col := range w.cols {
			widths[i] = utf8.RuneCountInString(col)
		}
	}
	for _, row := range w.rows {
		for i, cell := range row {
			for line := range strings.SplitSeq(cell, "\n") {
				widths[i] = max(widths[i], utf8.RuneCountInString(line))
			}
		}
	}
	borders := make([]string, len(widths))
	for i, width := range widths {
		borders[i] = strings.Repeat("-", width+2)
	}
	line := strings.Join(borders, "+")
	printRow := func(row []string) error {
		fields := make([][]string, len(row))
		height := 1
		for i, value := range row {
			fields[i] = strings.Split(value, "\n")
			height = max(height, len(fields[i]))
		}
		for j := 0; j < height; j++ {
			cells := make([]string, len(row))
			for i, lines := range fields {
				value := ""
				if j < len(lines) {
					value = lines[j]
				}
				cells[i] = pad(value, widths[i], false)
			}
			text := " " + strings.Join(cells, " | ") + " "
			if w.style == StyleTable {
				text = "|" + text + "|"
			}
			if err := w.line(text); err != nil {
				return err
			}
		}
		return nil
	}
	if w.style == StyleTable {
		line = "+" + line + "+"
		if err := w.line(line); err != nil {
			return err
		}
	}
	if w.style != styleAlignedTuples {
		if err := printRow(w.cols); err != nil {
			return err
		}
		if err := w.line(line); err != nil {
			return err
		}
	}
	for _, row := range w.rows {
		if err := printRow(row); err != nil {
			return err
		}
	}
	if w.style == StyleTable {
		return w.line(line)
	}
	if w.style == StyleAligned {
		return w.rowCount()
	}
	return nil
}

func (w *rowWriter) rowCount() error {
	label := "rows"
	if w.count == 1 {
		label = "row"
	}
	return w.line(fmt.Sprintf("(%d %s)", w.count, label))
}

