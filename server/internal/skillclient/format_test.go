package skillclient

import (
	"strings"
	"testing"
)

func TestWriteRowsStyles(t *testing.T) {
	cols := []string{"名", "text"}
	for _, tc := range []struct {
		style Style
		null  string
		want  string
	}{
		{StyleTable, "NULL", "+------+------+\n| 名    | text |\n+------+------+\n| NULL | 值    |\n|      | 次    |\n+------+------+\n"},
		{StyleVertical, "NULL", "*************************** 1. row ***************************\n   名: NULL\ntext: 值\n次\n"},
		{StyleBatch, "NULL", "名\ttext\nNULL\t值\\n次\n"},
		{StyleBatchNoHeader, "NULL", "NULL\t值\\n次\n"},
		{StyleExpanded, "", "-[ RECORD 1 ]-+-----\n名    | \ntext | 值\n次\n"},
		{StyleAligned, "", " 名 | text \n---+------\n   | 值    \n   | 次    \n(1 row)\n"},
		{StyleUnaligned, "", "名|text\n|值\n次\n(1 row)\n"},
		{StyleUnalignedTuples, "", "|值\n次\n"},
		{styleAlignedTuples, "", "  | 值 \n  | 次 \n"},
	} {
		var out strings.Builder
		if err := writeRows(&out, cols, [][]string{{tc.null, "值\n次"}}, tc.style); err != nil || out.String() != tc.want {
			t.Errorf("style %d: got %q (%v), want %q", tc.style, out.String(), err, tc.want)
		}
		out.Reset()
		if err := writeRows(&out, cols, nil, tc.style); err != nil || out.Len() != 0 {
			t.Errorf("style %d with no rows: %q (%v)", tc.style, out.String(), err)
		}
	}
	var out strings.Builder
	if err := WriteBatch(&out, []string{"x"}, [][]string{{"\\\t\r\n"}}, false); err != nil ||
		out.String() != "\\\\\\t\r\\n\n" {
		t.Errorf("batch escaping: %q %v", out.String(), err)
	}
}

