package pages

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"picus/internal/auth"
)

const (
	MaxCustomTemplateBlocks   = pageBlockLimit
	MaxCustomTemplateSlots    = 24
	MaxCustomTemplateSections = 12
	MaxCustomTemplateBytes    = 32 * 1024
)

type CustomTemplateLayout struct {
	LayoutPreset string            `json:"layout_preset,omitempty"`
	Blocks       []TemplateBlock   `json:"blocks"`
	Sections     []TemplateSection `json:"sections,omitempty"`
	Cover        []string          `json:"cover,omitempty"`
	Slots        []TemplateSlot    `json:"slots,omitempty"`
}

type CustomTemplate struct {
	ID                int64                 `json:"id"`
	Key               string                `json:"key"`
	Name              string                `json:"name"`
	Description       string                `json:"description"`
	Category          string                `json:"category"`
	Scope             string                `json:"scope"`
	Theme             string                `json:"theme"`
	BaseTemplateKey   string                `json:"base_template_key,omitempty"`
	TemplateKey       string                `json:"template_key"`
	TemplateVersion   int                   `json:"template_version"`
	LayoutSpec        *CustomTemplateLayout `json:"layout_spec,omitempty"`
	Bindings          map[string]SlotSource `json:"bindings"`
	OwnerID           int64                 `json:"owner_id"`
	AssistantEligible bool                  `json:"assistant_eligible"`
	CanEdit           bool                  `json:"can_edit"`
	CanDelete         bool                  `json:"can_delete"`
	CreatedAt         time.Time             `json:"created_at"`
	UpdatedAt         time.Time             `json:"updated_at"`
}

type customTemplateInput struct {
	Name            string                `json:"name"`
	Description     string                `json:"description,omitempty"`
	Category        string                `json:"category,omitempty"`
	Scope           string                `json:"scope,omitempty"`
	Theme           string                `json:"theme,omitempty"`
	BaseTemplateKey string                `json:"base_template_key,omitempty"`
	LayoutSpec      *CustomTemplateLayout `json:"layout_spec,omitempty"`
	Bindings        map[string]SlotSource `json:"bindings,omitempty"`
}

func IsCustomTemplate(key string) bool {
	id, ok := strings.CutPrefix(key, "custom:")
	_, valid := positiveID(id)
	return ok && valid
}

// IsSavedTemplate reports whether key references a user- or platform-saved
// template stored in page_templates (either personal:<id> or custom:<id>).
func IsSavedTemplate(key string) bool {
	return IsPersonalTemplate(key) || IsCustomTemplate(key)
}

func parseTemplateRef(key string) (id int64, isCustom, isPersonal bool) {
	if raw, ok := strings.CutPrefix(key, "custom:"); ok {
		if n, valid := positiveID(raw); valid {
			return n, true, false
		}
	}
	if raw, ok := strings.CutPrefix(key, "personal:"); ok {
		if n, valid := positiveID(raw); valid {
			return n, false, true
		}
	}
	return 0, false, false
}

func ValidTemplateScope(scope string) bool {
	return oneOf(scope, "personal", "platform")
}

func ValidTemplateCategory(category string) bool {
	return oneOf(category, TemplateCategoryIncident, TemplateCategoryAnalysis, TemplateCategoryPeriodic, TemplateCategoryChart)
}

func ValidTemplateTheme(theme string) bool {
	return oneOf(theme, "auto", "editorial", "executive", "compact", "technical")
}

func ValidLayoutPreset(preset string) bool {
	return oneOf(preset, "", "standard", "editorial", "executive", "two-column", "compact", "deck")
}

func validTemplateBlockType(kind string) bool {
	if _, ok := blockFields[kind]; ok {
		return true
	}
	return false
}

func validStudioString(s string, maxRunes int, allowEmpty bool) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return allowEmpty
	}
	if !short(trimmed, maxRunes) || IsProtocolText(trimmed) || !safeMarkdown(trimmed) {
		return false
	}
	if strings.ContainsAny(trimmed, "<>") {
		return false
	}
	for _, r := range trimmed {
		if r < 0x20 && r != '\t' {
			return false
		}
		if unicode.Is(unicode.Cc, r) && r != '\t' {
			return false
		}
	}
	return true
}

func normalizeAndValidateLayout(spec *CustomTemplateLayout) error {
	if spec == nil {
		return Issue{At: "layout_spec", Code: "schema_invalid", Hint: "layout_spec is required"}
	}
	if wire, err := json.Marshal(spec); err != nil || len(wire) > MaxCustomTemplateBytes {
		return Issue{At: "layout_spec", Code: "schema_invalid", Hint: "layout_spec exceeds 32 KiB"}
	}
	spec.LayoutPreset = strings.TrimSpace(spec.LayoutPreset)
	if !ValidLayoutPreset(spec.LayoutPreset) {
		return Issue{At: "layout_spec.layout_preset", Code: "schema_invalid", Hint: "unsupported layout_preset"}
	}
	if !within(len(spec.Blocks), 1, MaxCustomTemplateBlocks) {
		return Issue{At: "layout_spec.blocks", Code: "schema_invalid", Hint: fmt.Sprintf("blocks must contain 1 to %d entries", MaxCustomTemplateBlocks)}
	}
	if len(spec.Slots) > MaxCustomTemplateSlots {
		return Issue{At: "layout_spec.slots", Code: "schema_invalid", Hint: fmt.Sprintf("at most %d slots are allowed", MaxCustomTemplateSlots)}
	}
	if len(spec.Sections) > MaxCustomTemplateSections {
		return Issue{At: "layout_spec.sections", Code: "schema_invalid", Hint: fmt.Sprintf("at most %d sections are allowed", MaxCustomTemplateSections)}
	}
	slotKeys, err := validateCustomSlots(spec.Slots)
	if err != nil {
		return err
	}
	blockKeys, err := validateCustomBlocks(spec.Blocks, slotKeys)
	if err != nil {
		return err
	}
	if err := validateCustomSections(spec.Sections, blockKeys); err != nil {
		return err
	}
	return validateCustomCover(spec.Cover, blockKeys)
}

func validateCustomSlots(slots []TemplateSlot) (map[string]bool, error) {
	keys := make(map[string]bool, len(slots))
	for i := range slots {
		s := &slots[i]
		s.Key = strings.TrimSpace(s.Key)
		s.Label = strings.TrimSpace(s.Label)
		s.LabelKey = strings.TrimSpace(s.LabelKey)
		if !keyPattern.MatchString(s.Key) || keys[s.Key] {
			return nil, Issue{At: fmt.Sprintf("layout_spec.slots[%d].key", i), Code: "schema_invalid", Hint: "invalid or duplicate slot key"}
		}
		if s.Label == "" && s.LabelKey == "" {
			return nil, Issue{At: fmt.Sprintf("layout_spec.slots[%d].label", i), Code: "schema_invalid", Hint: "slot requires label or label_key"}
		}
		if !validStudioString(s.Label, 64, true) || (s.LabelKey != "" && !keyPattern.MatchString(s.LabelKey)) {
			return nil, Issue{At: fmt.Sprintf("layout_spec.slots[%d].label", i), Code: "schema_invalid", Hint: "invalid slot label"}
		}
		if len(s.Sources) > 8 {
			return nil, Issue{At: fmt.Sprintf("layout_spec.slots[%d].sources", i), Code: "schema_invalid", Hint: "too many slot sources"}
		}
		for j := range s.Sources {
			src := &s.Sources[j]
			src.Kind = strings.TrimSpace(src.Kind)
			src.Pick = strings.TrimSpace(src.Pick)
			if (src.Kind != "*" && !keyPattern.MatchString(src.Kind)) || (src.Pick != "" && !keyPattern.MatchString(src.Pick)) {
				return nil, Issue{At: fmt.Sprintf("layout_spec.slots[%d].sources[%d]", i, j), Code: "schema_invalid", Hint: "invalid slot source"}
			}
		}
		keys[s.Key] = true
	}
	return keys, nil
}

func validateCustomBlocks(blocks []TemplateBlock, slotKeys map[string]bool) (map[string]bool, error) {
	keys := make(map[string]bool, len(blocks))
	texts := 0
	for i := range blocks {
		b := &blocks[i]
		b.Key = strings.TrimSpace(b.Key)
		b.Type = strings.TrimSpace(b.Type)
		b.Kind = strings.TrimSpace(b.Kind)
		b.Title = strings.TrimSpace(b.Title)
		b.TitleKey = strings.TrimSpace(b.TitleKey)
		b.Width = cmp.Or(strings.TrimSpace(b.Width), "full")
		b.Unit = strings.TrimSpace(b.Unit)
		b.Orientation = strings.TrimSpace(b.Orientation)
		b.Palette = strings.TrimSpace(b.Palette)
		at := fmt.Sprintf("layout_spec.blocks[%d]", i)
		if !keyPattern.MatchString(b.Key) || keys[b.Key] {
			return nil, Issue{At: at + ".key", Code: "schema_invalid", Hint: "invalid or duplicate block key"}
		}
		if !validTemplateBlockType(b.Type) {
			return nil, Issue{At: at + ".type", Code: "schema_invalid", Hint: "unsupported block type"}
		}
		if b.Type == "text" {
			texts++
			if texts > textBlockLimit {
				return nil, Issue{At: "layout_spec.blocks", Code: "schema_invalid", Hint: fmt.Sprintf("at most %d text blocks are allowed", textBlockLimit)}
			}
		}
		if !oneOf(b.Width, "full", "two-thirds", "half", "one-third") {
			return nil, Issue{At: at + ".width", Code: "schema_invalid", Hint: "width must be full, two-thirds, half or one-third"}
		}
		if !validStudioString(b.Title, 48, true) || (b.TitleKey != "" && !keyPattern.MatchString(b.TitleKey)) {
			return nil, Issue{At: at + ".title", Code: "schema_invalid", Hint: "invalid block title"}
		}
		if !validStudioString(b.Unit, 24, true) {
			return nil, Issue{At: at + ".unit", Code: "schema_invalid", Hint: "invalid unit"}
		}
		if b.Type == "chart" {
			if b.Kind != "" && !oneOf(b.Kind, "line", "area", "bar", "stacked_bar", "pie", "donut", "heatmap", "gauge", "progress", "scatter", "sankey") {
				return nil, Issue{At: at + ".kind", Code: "schema_invalid", Hint: "unsupported chart kind"}
			}
			if !oneOf(b.Orientation, "", "horizontal", "vertical") {
				return nil, Issue{At: at + ".orientation", Code: "schema_invalid", Hint: "unsupported chart orientation"}
			}
			if !oneOf(b.Palette, "", "trend", "signals", "rank", "heat", "capacity") {
				return nil, Issue{At: at + ".palette", Code: "schema_invalid", Hint: "unsupported chart palette"}
			}
		} else if b.Kind != "" || b.Orientation != "" || b.Palette != "" {
			return nil, Issue{At: at + ".kind", Code: "schema_invalid", Hint: "chart options are only allowed on chart blocks"}
		}
		if len(b.Columns) > 6 {
			return nil, Issue{At: at + ".columns", Code: "schema_invalid", Hint: "at most 6 columns allowed"}
		}
		for _, col := range b.Columns {
			if !keyPattern.MatchString(col) {
				return nil, Issue{At: at + ".columns", Code: "schema_invalid", Hint: "invalid column key"}
			}
		}
		for _, ref := range append(slices.Clone(b.Slots), b.OptionalSlots...) {
			if !slotKeys[ref] {
				return nil, Issue{At: at + ".slots", Code: "schema_invalid", Hint: "block references undeclared slot " + ref}
			}
		}
		keys[b.Key] = true
	}
	return keys, nil
}

func validateCustomSections(sections []TemplateSection, blockKeys map[string]bool) error {
	assigned := map[string]bool{}
	numbers := map[string]bool{}
	for i := range sections {
		sec := &sections[i]
		sec.Number = strings.TrimSpace(sec.Number)
		if sec.Number == "" {
			sec.Number = strconv.Itoa(i + 1)
		}
		sec.Title = strings.TrimSpace(sec.Title)
		sec.TitleKey = strings.TrimSpace(sec.TitleKey)
		at := fmt.Sprintf("layout_spec.sections[%d]", i)
		if !short(sec.Number, 16) || !validStudioString(sec.Number, 16, false) || numbers[sec.Number] {
			return Issue{At: at + ".number", Code: "schema_invalid", Hint: "invalid or duplicate section number"}
		}
		if sec.Title == "" && sec.TitleKey == "" {
			return Issue{At: at + ".title", Code: "schema_invalid", Hint: "section requires title or title_key"}
		}
		if !validStudioString(sec.Title, 64, true) || (sec.TitleKey != "" && !keyPattern.MatchString(sec.TitleKey)) {
			return Issue{At: at + ".title", Code: "schema_invalid", Hint: "invalid section title"}
		}
		for _, bk := range sec.BlockKeys {
			if !blockKeys[bk] || assigned[bk] {
				return Issue{At: at + ".block_keys", Code: "schema_invalid", Hint: "section references unknown or duplicate block " + bk}
			}
			assigned[bk] = true
		}
		numbers[sec.Number] = true
	}
	return nil
}

func validateCustomCover(cover []string, blockKeys map[string]bool) error {
	if len(cover) > MaxCustomTemplateBlocks {
		return Issue{At: "layout_spec.cover", Code: "schema_invalid", Hint: fmt.Sprintf("cover supports at most %d block keys", MaxCustomTemplateBlocks)}
	}
	seen := map[string]bool{}
	for _, bk := range cover {
		if !blockKeys[bk] || seen[bk] {
			return Issue{At: "layout_spec.cover", Code: "schema_invalid", Hint: "cover references unknown or duplicate block " + bk}
		}
		seen[bk] = true
	}
	return nil
}

func validateCustomBindings(bindings map[string]SlotSource) (map[string]SlotSource, error) {
	out := make(map[string]SlotSource, len(bindings))
	if len(bindings) > MaxCustomTemplateSlots {
		return nil, Issue{At: "bindings", Code: "schema_invalid", Hint: "too many bindings"}
	}
	for k, src := range bindings {
		k = strings.TrimSpace(k)
		src.Kind = strings.TrimSpace(src.Kind)
		src.Pick = strings.TrimSpace(src.Pick)
		if !keyPattern.MatchString(k) || (src.Kind != "*" && !keyPattern.MatchString(src.Kind)) || (src.Pick != "" && !keyPattern.MatchString(src.Pick)) {
			return nil, Issue{At: "bindings." + k, Code: "schema_invalid", Hint: "invalid slot binding"}
		}
		out[k] = src
	}
	return out, nil
}

func layoutFromPageTemplate(t PageTemplate) *CustomTemplateLayout {
	cloned := cloneTemplate(t)
	return &CustomTemplateLayout{
		LayoutPreset: cmp.Or(cloned.LayoutPreset, defaultLayoutPreset(cloned.Category)),
		Blocks:       cloned.Blocks,
		Sections:     cloned.Sections,
		Cover:        cloned.Cover,
		Slots:        cloned.Slots,
	}
}

func customTemplateToPageTemplate(id int64, name, category, theme, baseKey string, baseVersion int, bindings map[string]SlotSource, spec *CustomTemplateLayout) (PageTemplate, bool) {
	if spec == nil {
		p := PersonalTemplate{TemplateKey: baseKey, TemplateVersion: baseVersion, Bindings: bindings}
		p.migrateTemplate()
		t, ok := templateVersion(p.TemplateKey, p.TemplateVersion)
		if !ok {
			return PageTemplate{}, false
		}
		for i, slot := range t.Slots {
			if binding, exists := p.Bindings[slot.Key]; exists {
				t.Slots[i].Sources = []SlotSource{binding}
			}
		}
		if theme != "" && ValidTemplateTheme(theme) {
			t.Theme = theme
		}
		t.AssistantEligible = p.AssistantEligible()
		return t, true
	}
	t := PageTemplate{
		Key:               "custom:" + strconv.FormatInt(id, 10),
		Version:           max(1, baseVersion),
		Title:             name,
		Category:          cmp.Or(category, TemplateCategoryAnalysis),
		Theme:             cmp.Or(theme, "auto"),
		LayoutPreset:      cmp.Or(spec.LayoutPreset, defaultLayoutPreset(category)),
		Entrypoints:       []string{"assistant", "manual_workflow"},
		Slots:             slices.Clone(spec.Slots),
		Blocks:            slices.Clone(spec.Blocks),
		Sections:          slices.Clone(spec.Sections),
		Cover:             slices.Clone(spec.Cover),
		ObservationLayout: len(spec.Slots) == 0,
		Example:           true,
	}
	base, _ := templateVersion(baseKey, baseVersion)
	for i := range t.Slots {
		slot := &t.Slots[i]
		slot.Sources = slices.Clone(slot.Sources)
		// Preserve the catalog label when Studio copies a built-in slot unchanged.
		if slot.LabelKey == "" && slot.Label != "" {
			if j := slices.IndexFunc(base.Slots, func(s TemplateSlot) bool {
				return s.Key == slot.Key && s.Label == slot.Label
			}); j >= 0 {
				slot.LabelKey = cmp.Or(base.Slots[j].LabelKey, "pages.slots."+slot.Key)
			}
		}
		if binding, exists := bindings[slot.Key]; exists {
			slot.Sources = []SlotSource{binding}
		}
	}
	for i := range t.Blocks {
		t.Blocks[i].Slots = slices.Clone(t.Blocks[i].Slots)
		t.Blocks[i].OptionalSlots = slices.Clone(t.Blocks[i].OptionalSlots)
		t.Blocks[i].Columns = slices.Clone(t.Blocks[i].Columns)
	}
	for i := range t.Sections {
		t.Sections[i].BlockKeys = slices.Clone(t.Sections[i].BlockKeys)
	}
	t.AssistantEligible = customLayoutAssistantEligible(t.Slots, bindings)
	return t, true
}

func customLayoutAssistantEligible(slots []TemplateSlot, bindings map[string]SlotSource) bool {
	return !slices.ContainsFunc(slots, func(s TemplateSlot) bool {
		if !s.Required {
			return false
		}
		if binding, saved := bindings[s.Key]; saved {
			return binding.Kind == "platform"
		}
		if len(s.Sources) == 0 {
			return false
		}
		return !slices.ContainsFunc(s.Sources, func(src SlotSource) bool { return src.Kind != "platform" })
	})
}

func (ct *CustomTemplate) finalize(u auth.User) {
	ct.Key = "custom:" + strconv.FormatInt(ct.ID, 10)
	ct.BaseTemplateKey = ct.TemplateKey
	if ct.Bindings == nil {
		ct.Bindings = map[string]SlotSource{}
	}
	if ct.LayoutSpec != nil {
		ct.AssistantEligible = customLayoutAssistantEligible(ct.LayoutSpec.Slots, ct.Bindings)
	} else {
		p := PersonalTemplate{TemplateKey: ct.TemplateKey, TemplateVersion: ct.TemplateVersion, Bindings: ct.Bindings}
		ct.AssistantEligible = p.AssistantEligible()
	}
	if ct.Scope == "platform" {
		ct.CanEdit = u.Can("admin")
		ct.CanDelete = u.Can("admin")
	} else {
		ct.CanEdit = ct.OwnerID == u.ID
		ct.CanDelete = ct.OwnerID == u.ID
	}
}
