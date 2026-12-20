package knowledge

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

func extReadPDF(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestPDFChromiumChinese uses a PDF printed by Edge (Chromium) from Chinese HTML, one section per page.
func TestPDFChromiumChinese(t *testing.T) {
	pages, err := pdfPages(extReadPDF(t, "edge-zh.pdf"))
	if err != nil {
		t.Fatalf("pdfPages: %v", err)
	}
	if len(pages) != 3 {
		t.Fatalf("want 3 pages, got %d: %q", len(pages), pages)
	}
	want := [][]string{
		{"MySQL 连接数打满处置手册", "max_connections", "SHOW PROCESSLIST", "不要直接重启数据库，先保留现场再处理。"},
		{"Redis 内存告警处置", "内存使用率超过百分之八十五时触发告警", "allkeys-lru", "repl_backlog_size"},
		{"磁盘空间清理流程", "/var/log", "logrotate", "清理之前请先通知业务负责人，确认无需回溯。"},
	}
	for i, phrases := range want {
		extContains(t, pages[i], phrases...)
	}
	// Text must stay on its own page.
	extNotContains(t, pages[0], "Redis", "logrotate")
	extNotContains(t, pages[2], "max_connections", "\x00")
}

// TestPDFWordChinese uses a PDF exported by Microsoft Word. Word emits one text object per run, so
// lines are fragmented, but the characters themselves must be intact.
func TestPDFWordChinese(t *testing.T) {
	pages, err := pdfPages(extReadPDF(t, "word-zh.pdf"))
	if err != nil {
		t.Fatalf("pdfPages: %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("want 2 pages, got %d: %q", len(pages), pages)
	}
	extContains(t, pages[0], "Kubernetes", "节点", "NotReady", "kubelet", "服务是否存活", "/var/log/messages", "确认磁盘与内存压力")
	extContains(t, pages[1], "备份恢复演练", "max_retention_days", "/data/backup", "为三十天", "全量备份", "增量备份")
	extNotContains(t, pages[0], "备份恢复演练")
}

func TestPDFInvalidInput(t *testing.T) {
	const broken = "文件损坏，或者不是有效的 PDF"
	good := extReadPDF(t, "edge-zh.pdf")
	cases := map[string][]byte{
		"empty":         nil,
		"text file":     []byte("这不是 PDF"),
		"header only":   []byte("%PDF-1.4\n"),
		"truncated":     good[:len(good)/2],
		"tail missing":  good[:len(good)-300],
		"zeroed middle": append(append([]byte{}, good[:2000]...), make([]byte, len(good)-2000)...),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := pdfPages(data)
			extUserError(t, err, broken)
		})
	}
}

// extBuildPDF writes a minimal PDF from numbered object bodies (object 1 must be the catalog).
func extBuildPDF(objects []string, trailerExtra string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, o := range objects {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, trailerExtra, xref)
	return b.Bytes()
}

func TestPDFPageWithoutTextIsEmpty(t *testing.T) {
	data := extBuildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>",
	}, "")
	pages, err := pdfPages(data)
	if err != nil {
		t.Fatalf("pdfPages: %v", err)
	}
	if len(pages) != 2 || pages[0] != "" || pages[1] != "" {
		t.Fatalf("want two empty pages, got %q", pages)
	}
}

func TestPDFPasswordProtected(t *testing.T) {
	// An Encrypt dictionary whose U entry cannot match the empty password.
	zeros, ones := strings.Repeat("00", 32), strings.Repeat("ff", 32)
	data := extBuildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>",
		fmt.Sprintf("<< /Filter /Standard /V 1 /R 2 /O <%s> /U <%s> /P -4 >>", zeros, ones),
	}, "/Encrypt 4 0 R /ID [<0123456789abcdef0123456789abcdef> <0123456789abcdef0123456789abcdef>]")
	_, err := pdfPages(data)
	extUserError(t, err, "设了密码")
}

func TestPDFCleanText(t *testing.T) {
	got := cleanPDFText("  第一行 \x00\r\n\r\n\r\n\r\n\r\n第二行\t\n\n\n")
	if want := "第一行\n\n第二行"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

// TestPDFWordKeepsVisualLines checks that a Word export comes out as one line per visual line:
// runs of different fonts on one line are joined, and automatic wrapping inside a Chinese
// word is a single newline (no blank line, no space).
func TestPDFWordKeepsVisualLines(t *testing.T) {
	pages, err := pdfPages(extReadPDF(t, "word-zh.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	extContains(t, pages[0],
		"Kubernetes 节点 NotReady 处置\n",
		"当节点状态变为 NotReady 时，先检查 kubelet 服务是否存活。\n",
		"2. 查看 /var/log/messages 中的报错\n",
	)
	extContains(t, pages[1], "max_retention_days 为三十天。\n")

	wrapped, err := pdfPages(extReadPDF(t, "word-wrap-zh.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(wrapped) != 1 {
		t.Fatalf("want 1 page, got %d", len(wrapped))
	}
	text := wrapped[0]
	extContains(t, text,
		"对参数 innodb_flush_log_at_trx_commit 与 sync_binlog 的取值是否符合当前业务\n对数据安全的要求。",
		"首先需要确认主库的写\n入压力是否异常",   // 写|入 split by wrapping
		"批量更新操\n作，必要时联系业务方拆分事务", // 操|作
		"SHOW SLAVE STATUS\n",
	)
	extNotContains(t, text, "\n\n\n", "写\n\n入", "写 \n", "\n 入")
	// Between two Chinese characters a wrap is only ever a single newline.
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "" && l != "" {
			t.Errorf("whitespace-only line %q", l)
		}
	}
}

// TestPDFChromiumType3Fonts uses a PDF printed by Edge from pandoc HTML (testdata made from
// server/internal/knowledge/testdata/samples/kafka-consumer-lag.md). Chromium embeds the body fonts as Type3 fonts whose
// /Encoding is a /Differences table of glyph names; the text is only in their ToUnicode CMaps,
// which the PDF library ignores for such fonts ("Rebalance" came out as "6(SFCBMBODF").
func TestPDFChromiumType3Fonts(t *testing.T) {
	pages, err := pdfPages(extReadPDF(t, "edge-pandoc-zh.pdf"))
	if err != nil {
		t.Fatalf("pdfPages: %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("want 2 pages, got %d: %q", len(pages), pages)
	}
	extContains(t, pages[0],
		"Kafka 消费积压排查",
		"适用于 Kafka 2.8 及以上集群。当告警",
		"kafka_consumergroup_lag > 100000",
		"4. rebalance 频繁",
		"常见原因与参数",
		"max.poll.interval.ms", "max.poll.records", "CommitFailedException",
		"心跳超时时间",
		"（例如 600000），但不要无限放大，否则真正宕机",
		"，滚动发布时避免不必要的 rebalance。",
	)
	extContains(t, pages[1], "CooperativeStickyAssignor", "分配策略，降低 rebalance 的")
	for i, p := range pages {
		// Raw glyph codes, Kangxi radicals (⽤ U+2F64, ⼤ U+2F24) and simplified radicals (⻅ U+2EC5).
		extNotContains(t, p, "SFCBMBODF", "�", "⽤", "⼤", "⻅")
		if st := countGarble(p); st.bad != 0 || st.latin1 != 0 || st.private != 0 {
			t.Errorf("page %d: unexpected characters %+v", i+1, st)
		}
	}
	extNotContains(t, pages[0], "CooperativeStickyAssignor")
}

// TestPDFGarbleCheckOnLibraryOutput feeds the check what the PDF library alone extracts from
// the Type3 PDF: it must be recognized as garbled, while every real test PDF is not.
func TestPDFGarbleCheckOnLibraryOutput(t *testing.T) {
	data := extReadPDF(t, "edge-pandoc-zh.pdf")
	reader, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var raw []string
	for i := 1; i <= reader.NumPage(); i++ {
		s, err := reader.Page(i).GetPlainText(nil)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, cleanPDFText(s))
	}
	if text := strings.Join(raw, "\n"); !pdfTextGarbled(text) {
		t.Fatalf("library output not recognized as garbled: %+v\n%s", countGarble(text), text)
	}
	for _, name := range []string{"edge-zh.pdf", "word-zh.pdf", "word-wrap-zh.pdf", "edge-pandoc-zh.pdf"} {
		pages, err := pdfPages(extReadPDF(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if text := strings.Join(pages, "\n"); pdfTextGarbled(text) {
			t.Errorf("%s judged garbled: %+v", name, countGarble(text))
		}
	}
}

func TestPDFTextGarbled(t *testing.T) {
	garbled := map[string]string{
		// The first lines of edge-pandoc-zh.pdf as the PDF library decodes them.
		"type3 glyph codes": ",BGLB\x01Ú\u0089=áá5\nUuè\x01,BGLB\x01\x13\x0f\x19\x01!@d\x1eöz£ ·\x01\nkafka_consumergroup_lag > 100000\n\x01P>\x01\x16\n`ö·htû$ÞÚ¿TRF2³Ñó­\x04QE\x01³´G·X{×á5z\n\x15\x0f\x01SFCBMBODF\x01æ\u0091\ný³ÓÚ\u0089X6(Uý\x01\nAttempt to heartbeat failed since group is\n\nrebalancing",
		"replacement chars": strings.Repeat("��� 告警 ", 10),
		"private use":       strings.Repeat(" ab ", 10),
		"latin-1 symbols":   strings.Repeat("¤¦¨ ª¬¿¡ abcdefgh ", 10),
	}
	for name, s := range garbled {
		if !pdfTextGarbled(s) {
			t.Errorf("%s: not judged garbled: %+v", name, countGarble(s))
		}
	}
	normal := map[string]string{
		"chinese":                  "不要直接重启数据库，先保留现场再处理。内存使用率超过百分之八十五时触发告警。",
		"mixed":                    "当节点状态变为 NotReady 时，先检查 kubelet 服务是否存活。查看 /var/log/messages 中的报错。",
		"english":                  "Attempt to heartbeat failed since group is rebalancing; increase max.poll.interval.ms.",
		"french":                   "Évitez de redémarrer le serveur : conservez d'abord l'état « tel quel » et vérifiez les journaux à 10 °C près.",
		"german":                   "Größere Änderungen müssen vorher über das Ticketsystem genehmigt werden; Rückfragen an die Bereitschaft.",
		"icelandic":                "Þjónninn ræsist ekki aftur fyrr en búið er að skoða ðagbókina og staðfesta að diskurinn sé í lagi.",
		"middle dot and copyright": "版权所有 © 2026 平台组 · 运维手册 · 第三版 · 仅供内部使用 · 请勿外传",
		"wingdings bullets":        " 检查 kubelet 服务是否存活\n 查看系统日志中的报错\n 确认磁盘与内存压力\n 必要时重启节点",
		"short":                    "\x01\x02\x03",
	}
	for name, s := range normal {
		if pdfTextGarbled(s) {
			t.Errorf("%s: judged garbled: %+v", name, countGarble(s))
		}
	}
}

// TestPDFGarbledRejected checks that a PDF whose text cannot be decoded is refused. Its only
// font has neither an /Encoding nor a ToUnicode CMap, so the codes come out as U+FFFD.
func TestPDFGarbledRejected(t *testing.T) {
	content := "BT /F1 12 Tf 20 100 Td <" + strings.Repeat("0102030405060708", 8) + "> Tj ET"
	data := extBuildPDF([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
		"<< /Type /Font /Subtype /TrueType /BaseFont /Glyphs >>",
	}, "")
	_, err := pdfPages(data)
	extUserError(t, err, "这份 PDF 的文字无法正确提取")
}

func TestPDFToUnicodeCMap(t *testing.T) {
	src := `/CIDInit /ProcSet findresource begin 12 dict begin begincmap
/CMapName /Test def
2 begincodespacerange <00> <7F> <8000> <FFFF> endcodespacerange
2 beginbfchar <35> <67E5> (A) <0041> endbfchar
3 beginbfrange
<31> <33> <8FDE>
<8001> <8003> [<0078> <0079> <D83DDE00>]
<9000> <9001> <00660069>
endbfrange
endcmap CMapName currentdict /CMap defineresource pop end end`
	m := parseCMapBytes(src)
	if m == nil {
		t.Fatal("no cmap")
	}
	d := &cmapDecoder{cmap: m, composite: true}
	cases := map[string]string{
		"\x35":             string(rune(0x67E5)),
		"A":                "A",
		"\x31\x32\x33":     string([]rune{0x8FDE, 0x8FDF, 0x8FE0}),
		"\x80\x01\x80\x03": "x\U0001F600",
		"\x90\x01":         "fj", // the last unit is incremented
		"\x35\x80\x02\x31": string(rune(0x67E5)) + "y" + string(rune(0x8FDE)),
		"\x40":             "�", // in the codespace but unmapped
	}
	for raw, want := range cases {
		if got := d.Decode(raw); got != want {
			t.Errorf("Decode(%q) = %q, want %q", raw, got, want)
		}
	}
	if parseCMapBytes("begincmap endcmap") != nil {
		t.Error("a CMap without mappings should be nil")
	}
}
