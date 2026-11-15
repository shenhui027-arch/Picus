package knowledge

import (
	"strings"
	"testing"
)

func TestSectionBody(t *testing.T) {
	farBefore := strings.Repeat("远", 500)
	before, hit, after := strings.Repeat("前", 400), strings.Repeat("中", 400), strings.Repeat("后", 400)
	farAfter := strings.Repeat("末", 200)
	oversized := strings.Repeat("长", sectionTokensMax+1)
	cases := []struct {
		name   string
		chunks []sectionChunk
		hit    int
		want   SectionBody
	}{
		{
			name:   "all chunks fit with rune offsets",
			chunks: []sectionChunk{{4, "开头😀"}, {5, "命中𠮷"}, {6, "结尾"}},
			hit:    5,
			want:   SectionBody{Content: "开头😀\n\n命中𠮷\n\n结尾", HitStart: 5, HitEnd: 8, Chunks: 3, FirstOrdinal: 4, LastOrdinal: 6},
		},
		{
			name:   "neighbours alternate and the other side can still fit",
			chunks: []sectionChunk{{10, farBefore}, {11, before}, {12, hit}, {13, after}, {14, farAfter}},
			hit:    12,
			want: SectionBody{Content: before + "\n\n" + hit + "\n\n" + after + "\n\n" + farAfter,
				HitStart: 402, HitEnd: 802, Chunks: 5, Truncated: true, FirstOrdinal: 11, LastOrdinal: 14},
		},
		{
			name:   "before is tried first at the limit",
			chunks: []sectionChunk{{2, strings.Repeat("前", 500)}, {3, strings.Repeat("中", 1000)}, {4, "后"}},
			hit:    3,
			want: SectionBody{Content: strings.Repeat("前", 500) + "\n\n" + strings.Repeat("中", 1000),
				HitStart: 502, HitEnd: 1502, Chunks: 3, Truncated: true, FirstOrdinal: 2, LastOrdinal: 3},
		},
		{
			name:   "oversized hit stays whole with neighbours left out",
			chunks: []sectionChunk{{7, "前"}, {8, oversized}, {9, "后"}},
			hit:    8,
			want:   SectionBody{Content: oversized, HitEnd: sectionTokensMax + 1, Chunks: 3, Truncated: true, FirstOrdinal: 8, LastOrdinal: 8},
		},
		{
			name:   "oversized single chunk has nothing left out",
			chunks: []sectionChunk{{8, oversized}},
			hit:    8,
			want:   SectionBody{Content: oversized, HitEnd: sectionTokensMax + 1, Chunks: 1, FirstOrdinal: 8, LastOrdinal: 8},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := sectionBody(c.chunks, c.hit); got != c.want {
				t.Fatalf("section body = %+v, want %+v", got, c.want)
			}
		})
	}
}
