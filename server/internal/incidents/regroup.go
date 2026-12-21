package incidents

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"picus/internal/auth"
)

var errGroupNotFound = errors.New("fault group not found")

// regroup runs a person's correction of an incident's group: "remove" takes it out into a group of
// its own, "move" puts it into group target, "primary" makes it its group's primary. The rules
// respect it afterwards: an incident taken out of a group is never put together with its members
// again by them, one a person placed is not moved by them, and a primary a person chose stays while
// it is a member.
func (s *Service) regroup(ctx context.Context, id int64, action string, target, expected int64, user auth.User) error {
	f := s.fuser(ctx) // before the transaction: see Service.fuser
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.regroupIn(ctx, tx, f, id, action, target, expected, user)
	})
}

func (s *Service) regroupIn(ctx context.Context, tx pgx.Tx, f fuser, id int64, action string, target, expected int64, user auth.User) error {
	actor := cmp.Or(user.DisplayName, user.Username)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, int64(fusionLock)); err != nil {
		return fmt.Errorf("lock fault groups: %w", err)
	}
	selfs, err := loadItems(ctx, tx, `i.id = $1`, id)
	if err != nil {
		return err
	}
	if len(selfs) == 0 {
		return errNotFound
	}
	self := selfs[0]
	if expected != 0 && self.GroupID != expected {
		return conflictError{code: "group_changed", text: "事件已不在故障组里，这条建议已过时"}
	}
	if self.GroupID == 0 {
		return errGroupNotFound
	}
	var others int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM fault_group_members WHERE group_id = $1 AND incident_id <> $2`, self.GroupID, id).Scan(&others); err != nil {
		return fmt.Errorf("count fault group: %w", err)
	}
	var code string
	var params map[string]any
	to := self.GroupID // the group it is in afterwards, for the audit
	switch action {
	case "remove":
		if others == 0 {
			return conflictError{code: "group_alone", text: "事件已经单独成组"}
		}
		if err := exclude(ctx, tx, id, self.GroupID); err != nil {
			return err
		}
		newID, err := s.newGroup(ctx, tx, f, id, SourceManual, actor, self.StartedAt)
		if err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, id, actor, map[string]any{"to": newID}); err != nil {
			return err
		}
		to = newID
		code, params = TimelineGroupRemoved, map[string]any{"group": self.GroupID}
	case "move":
		if target == self.GroupID {
			return conflictError{code: "group_same", text: "事件已经在这个故障组里"}
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fault_groups WHERE id = $1)`, target).Scan(&exists); err != nil {
			return fmt.Errorf("find fault group: %w", err)
		}
		if !exists {
			return errGroupNotFound
		}
		if others > 0 {
			if err := exclude(ctx, tx, id, self.GroupID); err != nil {
				return err
			}
		}
		// A person putting it together with the members of target undoes taking it apart from them.
		if _, err := tx.Exec(ctx, `DELETE FROM fault_group_exclusions x USING fault_group_members gm
			WHERE gm.group_id = $2 AND `+excludedBy, id, target); err != nil {
			return fmt.Errorf("clear exclusion: %w", err)
		}
		if err := s.join(ctx, tx, id, target, SourceManual, nil, 0, []Reason{{Code: "manual"}}, actor, self.StartedAt); err != nil {
			return err
		}
		if err := s.refreshPrimary(ctx, tx, f, target); err != nil {
			return err
		}
		if err := s.leftBehind(ctx, tx, f, self.GroupID, id, actor, map[string]any{"to": target}); err != nil {
			return err
		}
		to = target
		code, params = TimelineGroupMoved, map[string]any{"group": target}
	case "primary":
		if _, err := tx.Exec(ctx, `UPDATE fault_groups SET primary_incident_id = $2, primary_pinned = true WHERE id = $1`, self.GroupID, id); err != nil {
			return fmt.Errorf("set fault group primary: %w", err)
		}
		if err := s.refreshPrimary(ctx, tx, f, self.GroupID); err != nil {
			return err
		}
		if err := logGroup(ctx, tx, self.GroupID, "primary", &id, actor, map[string]any{"reason": Reason{Code: "primary_manual"}}); err != nil {
			return err
		}
		code, params = TimelineGroupPrimary, map[string]any{"group": self.GroupID}
	default:
		return fmt.Errorf("unknown group action %q", action)
	}
	if err := addTimeline(ctx, tx, id, "human", actor, code, params, ""); err != nil {
		return err
	}
	auditTarget := fmt.Sprintf("incident:%d group:%d", id, self.GroupID)
	if to != self.GroupID {
		auditTarget = fmt.Sprintf("incident:%d group:%d->%d", id, self.GroupID, to)
	}
	if err := auth.AuditDetailIn(ctx, tx, user.Username, "incident.group_"+action, auditTarget,
		map[string]any{"from_group": self.GroupID, "to_group": to}); err != nil {
		return err
	}
	if action == "move" || action == "remove" {
		inc, err := getIncident(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, hook := range s.regroupHooks {
			if err := hook(ctx, tx, Change{Kind: ChangeRegrouped, Incident: inc}); err != nil {
				return err
			}
		}
	}
	return nil
}

// exclude records that a person took the incident apart from every other member of the group, one
// pair each (the smaller id first): the rules never put it together with any of them again, in
// whatever group either ends up.
func exclude(ctx context.Context, tx pgx.Tx, id, groupID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO fault_group_exclusions (incident_a, incident_b)
		SELECT LEAST($1, incident_id), GREATEST($1, incident_id) FROM fault_group_members
		 WHERE group_id = $2 AND incident_id <> $1
		ON CONFLICT DO NOTHING`, id, groupID)
	if err != nil {
		return fmt.Errorf("record exclusion: %w", err)
	}
	return nil
}

// Reading groups.
