package knowledge

import (
	"bytes"
	"encoding/xml"
	"regexp"
	"strconv"
	"strings"
)

type docxStyle struct {
	name    string
	basedOn string
	outline int // 0-based outline level, -1 when unset
	numID   string
	ilvl    int // -1 when unset
}

// docxNumbering answers "is this list level ordered?" from numbering.xml.
type docxNumbering map[string]map[int]bool // numId -> ilvl -> ordered

func docxAttr(se xml.StartElement, local string) string {
	for _, a := range se.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

func parseDocxStyles(b []byte) map[string]*docxStyle {
	styles := map[string]*docxStyle{}
	d := newDocxDecoder(bytes.NewReader(b))
	var stack []string
	var cur *docxStyle
	for {
		tok, err := d.Token()
		if err != nil {
			break // a damaged styles part only costs us the style information
		}
		switch t := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, t.Name.Local)
			switch t.Name.Local {
			case "style":
				if id := docxAttr(t, "styleId"); id != "" {
					cur = &docxStyle{outline: -1, ilvl: -1}
					styles[id] = cur
				}
			case "name":
				if cur != nil && parent == "style" {
					cur.name = docxAttr(t, "val")
				}
			case "basedOn":
				if cur != nil && parent == "style" {
					cur.basedOn = docxAttr(t, "val")
				}
			case "outlineLvl":
				if cur != nil && parent == "pPr" {
					if n, err := strconv.Atoi(docxAttr(t, "val")); err == nil {
						cur.outline = n
					}
				}
			case "numId":
				if cur != nil && parent == "numPr" {
					cur.numID = docxAttr(t, "val")
				}
			case "ilvl":
				if cur != nil && parent == "numPr" {
					if n, err := strconv.Atoi(docxAttr(t, "val")); err == nil {
						cur.ilvl = n
					}
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			if t.Name.Local == "style" {
				cur = nil
			}
		}
	}
	return styles
}

func parseDocxNumbering(b []byte) docxNumbering {
	abstract := map[string]map[int]bool{}
	nums := map[string]string{}
	d := newDocxDecoder(bytes.NewReader(b))
	var stack []string
	var absID, numID string
	lvl := -1
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			parent := ""
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			stack = append(stack, t.Name.Local)
			switch t.Name.Local {
			case "abstractNum":
				absID = docxAttr(t, "abstractNumId")
				abstract[absID] = map[int]bool{}
			case "lvl":
				if absID != "" {
					n, err := strconv.Atoi(docxAttr(t, "ilvl"))
					if err != nil {
						n = -1
					}
					lvl = n
				}
			case "numFmt":
				if absID != "" && lvl >= 0 && parent == "lvl" {
					f := docxAttr(t, "val")
					abstract[absID][lvl] = f != "bullet" && f != "none"
				}
			case "num":
				numID = docxAttr(t, "numId")
			case "abstractNumId":
				if numID != "" && parent == "num" {
					nums[numID] = docxAttr(t, "val")
				}
			}
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			switch t.Name.Local {
			case "abstractNum":
				absID, lvl = "", -1
			case "lvl":
				lvl = -1
			case "num":
				numID = ""
			}
		}
	}
	out := docxNumbering{}
	for n, a := range nums {
		out[n] = abstract[a]
	}
	return out
}

func (n docxNumbering) ordered(numID string, ilvl int) bool {
	return n[numID][ilvl]
}

var (
	headingNameRE = regexp.MustCompile(`^(?:heading|标题)([1-9])$`)
	codeStyleName = map[string]bool{
		"sourcecode": true, "code": true, "代码": true, "代码块": true,
		"htmlpreformatted": true, "preformattedtext": true,
	}
	quoteStyleName = map[string]bool{"blocktext": true, "quote": true, "引用": true}
	tocNameRE      = regexp.MustCompile(`^(?:toc|目录)[1-9]$`)
	monoFonts      = map[string]bool{
		"consolas": true, "courier new": true, "courier": true, "menlo": true, "monaco": true,
		"lucida console": true, "source code pro": true, "dejavu sans mono": true, "cascadia code": true,
		"cascadia mono": true, "fira code": true, "jetbrains mono": true,
	}
)

func docxNormStyleName(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
}

// docx_chain returns the style and its ancestors (nearest first). An unknown style ID is treated as
// a style named after the ID, which covers files without a styles part.
func docxChain(styles map[string]*docxStyle, id string) []*docxStyle {
	var out []*docxStyle
	seen := map[string]bool{}
	for id != "" && !seen[id] && len(out) < 12 {
		seen[id] = true
		s := styles[id]
		if s == nil {
			s = &docxStyle{name: id, outline: -1, ilvl: -1}
		}
		out = append(out, s)
		id = s.basedOn
	}
	return out
}

func headingLevelOf(styles map[string]*docxStyle, id string) int {
	for _, s := range docxChain(styles, id) {
		n := docxNormStyleName(s.name)
		if m := headingNameRE.FindStringSubmatch(n); m != nil {
			l, _ := strconv.Atoi(m[1])
			return min(l, 6)
		}
		if n == "title" || n == "标题" {
			return 1
		}
		if s.outline >= 0 && s.outline <= 5 {
			return s.outline + 1
		}
	}
	return 0
}

func styleNameMatches(styles map[string]*docxStyle, id string, set map[string]bool, re *regexp.Regexp) bool {
	for _, s := range docxChain(styles, id) {
		n := docxNormStyleName(s.name)
		if set != nil && set[n] || re != nil && re.MatchString(n) {
			return true
		}
	}
	return false
}

func styleNum(styles map[string]*docxStyle, id string) (numID string, ilvl int) {
	ilvl = -1
	for _, s := range docxChain(styles, id) {
		if numID == "" {
			numID = s.numID
		}
		if ilvl < 0 {
			ilvl = s.ilvl
		}
	}
	return numID, ilvl
}

// ---- document parsing ----
