// Package skills keeps the written methods ("skills") an assistant can load while it works on a
// problem: a name, a one-line description, and Markdown steps. Some ship with the server and are
// refreshed on start; people add their own, and can import and export them.
//
// A skill is only text. Loading one never adds a tool or a permission to a run; it tells the model
// how to use the tools the run already has.
package skills

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/auth"
)

const (
	maxName         = 60
	maxDescription  = 200
	maxCategory     = 20
	maxInstructions = 20000
	maxTools        = 20
	builtinOwner    = "内置"
)

var toolNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

var (
	errNotFound      = errors.New("skill not found")
	errNameTaken     = errors.New("skill name taken")
	errBuiltinEdit   = errors.New("built-in skill cannot be edited")
	errBuiltinDelete = errors.New("built-in skill cannot be deleted")
)

// Skill is a skill as shown to people. Lists leave Instructions out.
type Skill struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// DisplayName and DisplayDescription are what the console shows, in its language for a built-in skill;
	// Name stays the key that workflows, exports and load_skill use.
	DisplayName        string     `json:"display_name"`
	DisplayDescription string     `json:"display_description"`
	Category           string     `json:"category"`
	Instructions       string     `json:"instructions,omitempty"`
	Tools              []string   `json:"tools"`
	Builtin            bool       `json:"builtin"`
	Enabled            bool       `json:"enabled"`
	Uses               int64      `json:"uses"`
	LastUsedAt         *time.Time `json:"last_used_at"`
	Owner              string     `json:"owner"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// Input is the content of a skill: what people type in, what a file holds, what is exported.
type Input struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Category     string   `json:"category"`
	Instructions string   `json:"instructions"`
	Tools        []string `json:"tools"`
}

// Module is the skills feature: HTTP API, built-in content, and the agent.Source.
type Module struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	// source holds the built-in skill files; tests replace it.
	source          fs.FS
	builtinMetadata map[string]frontMatter
}

func New(pool *pgxpool.Pool, log *slog.Logger) *Module {
	return &Module{pool: pool, log: log, source: embeddedBuiltins()}
}

func (m *Module) localizeBuiltin(s Skill, lang string) Skill {
	s.DisplayName, s.DisplayDescription = s.Name, s.Description
	if s.Builtin && (lang == "zh-TW" || lang == "en") {
		if translation, ok := m.builtinMetadata[s.Name].I18n[lang]; ok {
			s.DisplayName, s.DisplayDescription = translation.Name, translation.Description
		}
	}
	return s
}

// normalized trims the text fields and makes the tool list non-nil.
func (in Input) normalized() Input {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.Category = strings.TrimSpace(in.Category)
	in.Instructions = strings.TrimSpace(in.Instructions)
	if in.Tools == nil {
		in.Tools = []string{}
	}
	return in
}

type inputProblem struct {
	Code    string
	Message string
	Params  map[string]any
}

func (p *inputProblem) Error() string { return p.Message }

// validate checks a normalized input and returns an *inputProblem on failure.
func (in Input) validate() error {
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > maxName:
		return &inputProblem{
			Code:    "skills.invalid_name",
			Message: fmt.Sprintf("技能名称不能为空，且不超过 %d 个字", maxName),
			Params:  map[string]any{"max": maxName},
		}
	case in.Description == "" || utf8.RuneCountInString(in.Description) > maxDescription:
		return &inputProblem{
			Code:    "skills.invalid_description",
			Message: fmt.Sprintf("一句话说明不能为空，且不超过 %d 个字", maxDescription),
			Params:  map[string]any{"max": maxDescription},
		}
	case utf8.RuneCountInString(in.Category) > maxCategory:
		return &inputProblem{
			Code:    "skills.invalid_category",
			Message: fmt.Sprintf("分类不超过 %d 个字", maxCategory),
			Params:  map[string]any{"max": maxCategory},
		}
	case in.Instructions == "" || utf8.RuneCountInString(in.Instructions) > maxInstructions:
		return &inputProblem{
			Code:    "skills.invalid_instructions",
			Message: fmt.Sprintf("步骤正文不能为空，且不超过 %d 个字符", maxInstructions),
			Params:  map[string]any{"max": maxInstructions},
		}
	case len(in.Tools) > maxTools:
		return &inputProblem{
			Code:    "skills.too_many_tools",
			Message: fmt.Sprintf("建议使用的工具最多 %d 个", maxTools),
			Params:  map[string]any{"max": maxTools},
		}
	}
	for _, tool := range in.Tools {
		if !toolNamePattern.MatchString(tool) {
			return &inputProblem{
				Code:    "skills.invalid_tool_name",
				Message: fmt.Sprintf("工具名「%s」不合法：只能含字母、数字、下划线和连字符，1 到 64 个字符", tool),
				Params:  map[string]any{"tool": tool, "max": 64},
			}
		}
	}
	return nil
}

// querier is what a pool and a transaction have in common for reading.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

const columns = `id, name, description, category, %s, tools, builtin, enabled, uses, last_used_at, owner, created_at, updated_at`

func selectSQL(withBody bool) string {
	body := `''`
	if withBody {
		body = `instructions`
	}
	return `SELECT ` + fmt.Sprintf(columns, body) + ` FROM skills`
}

func scanSkill(row pgx.Row) (Skill, error) {
	var s Skill
	err := row.Scan(&s.ID, &s.Name, &s.Description, &s.Category, &s.Instructions, &s.Tools, &s.Builtin,
		&s.Enabled, &s.Uses, &s.LastUsedAt, &s.Owner, &s.CreatedAt, &s.UpdatedAt)
	if s.Tools == nil {
		s.Tools = []string{}
	}
	return s, err
}

// query reads skills matching where (which may be empty) in the order people see them.
func query(ctx context.Context, db querier, withBody bool, where string, args ...any) ([]Skill, error) {
	sql := selectSQL(withBody)
	if where != "" {
		sql += ` WHERE ` + where
	}
	rows, err := db.Query(ctx, sql+` ORDER BY uses DESC, name, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Skill{}
	for rows.Next() {
		s, err := scanSkill(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return items, rows.Err()
}

func get(ctx context.Context, db querier, id int64) (Skill, error) {
	s, err := scanSkill(db.QueryRow(ctx, selectSQL(true)+` WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Skill{}, errNotFound
	}
	return s, err
}

// ownerOf is how a person is named on the skills they create.
func ownerOf(user auth.User) string {
	if name := strings.TrimSpace(user.DisplayName); name != "" {
		return name
	}
	return user.Username
}

// insert adds a custom skill and reports errNameTaken when the name is in use.
func insert(ctx context.Context, tx pgx.Tx, in Input, owner string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO skills (name, description, category, instructions, tools, owner)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (name) DO NOTHING RETURNING id`,
		in.Name, in.Description, in.Category, in.Instructions, in.Tools, owner).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, errNameTaken
	}
	return id, err
}

func target(id int64) string { return fmt.Sprintf("skill:%d", id) }

// create adds a custom skill and its audit row in one transaction.
func (m *Module) create(ctx context.Context, user auth.User, in Input, action string) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var err error
		if id, err = insert(ctx, tx, in, ownerOf(user)); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, action, target(id))
	})
	return id, err
}

func (m *Module) update(ctx context.Context, user auth.User, id int64, in Input) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var builtin bool
		err := tx.QueryRow(ctx, `SELECT builtin FROM skills WHERE id = $1 FOR UPDATE`, id).Scan(&builtin)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if builtin {
			return errBuiltinEdit
		}
		_, err = tx.Exec(ctx, `
			UPDATE skills SET name = $2, description = $3, category = $4, instructions = $5, tools = $6, updated_at = now()
			WHERE id = $1`, id, in.Name, in.Description, in.Category, in.Instructions, in.Tools)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return errNameTaken
		}
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "skills.update", target(id))
	})
}

func (m *Module) remove(ctx context.Context, user auth.User, id int64) error {
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var builtin bool
		err := tx.QueryRow(ctx, `SELECT builtin FROM skills WHERE id = $1 FOR UPDATE`, id).Scan(&builtin)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if builtin {
			return errBuiltinDelete
		}
		if _, err := tx.Exec(ctx, `DELETE FROM skills WHERE id = $1`, id); err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "skills.delete", target(id))
	})
}

func (m *Module) setEnabled(ctx context.Context, user auth.User, id int64, enabled bool) error {
	action := "skills.disable"
	if enabled {
		action = "skills.enable"
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE skills SET enabled = $2 WHERE id = $1`, id, enabled)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errNotFound
		}
		return auth.AuditIn(ctx, tx, user.Username, action, target(id))
	})
}

// copyName names the copy of a skill: "<name>（副本）", then "（副本 2）" and so on until it is free.
func copyName(ctx context.Context, tx pgx.Tx, name string) (string, error) {
	for n := 1; ; n++ {
		suffix := "（副本）"
		if n > 1 {
			suffix = fmt.Sprintf("（副本 %d）", n)
		}
		base := []rune(name)
		if room := maxName - utf8.RuneCountInString(suffix); len(base) > room {
			base = base[:room]
		}
		candidate := string(base) + suffix
		var taken bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM skills WHERE name = $1)`, candidate).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
	}
}

func (m *Module) copySkill(ctx context.Context, user auth.User, id int64) (int64, error) {
	var newID int64
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		src, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		name, err := copyName(ctx, tx, src.Name)
		if err != nil {
			return err
		}
		newID, err = insert(ctx, tx, Input{
			Name: name, Description: src.Description, Category: src.Category, Instructions: src.Instructions, Tools: src.Tools,
		}, ownerOf(user))
		if err != nil {
			return err
		}
		return auth.AuditIn(ctx, tx, user.Username, "skills.copy", target(newID))
	})
	return newID, err
}

// importResult is the outcome for one imported skill.
type importResult struct {
	Name   string         `json:"name"`
	Status string         `json:"status"` // "created" or "skipped"
	Reason string         `json:"reason"`
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// importSkills creates what can be created and says why the rest was skipped. It is one
// transaction, so the audit rows and the skills agree.
func (m *Module) importSkills(ctx context.Context, user auth.User, items []Input) ([]importResult, error) {
	results := make([]importResult, 0, len(items))
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		results = results[:0]
		for _, raw := range items {
			in := raw.normalized()
			result := importResult{Name: in.Name, Status: "skipped"}
			if err := in.validate(); err != nil {
				problem := err.(*inputProblem)
				result.Code, result.Reason, result.Params = problem.Code, problem.Message, problem.Params
				results = append(results, result)
				continue
			}
			id, err := insert(ctx, tx, in, ownerOf(user))
			switch {
			case errors.Is(err, errNameTaken):
				result.Code = "skills.name_taken"
				result.Reason = "已有同名技能，没有覆盖"
			case err != nil:
				return err
			default:
				if err := auth.AuditIn(ctx, tx, user.Username, "skills.import", target(id)); err != nil {
					return err
				}
				result.Status = "created"
			}
			results = append(results, result)
		}
		return nil
	})
	return results, err
}
