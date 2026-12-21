package knovia

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

func (s *Server) adminList(w http.ResponseWriter, r *http.Request, u User) error {
	return s.adminListWithWarning(w, r, u, "")
}

func (s *Server) adminListWithWarning(w http.ResponseWriter, r *http.Request, u User, warning string) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	data, err := readSettings(tx, map[string]settingsQuery{
		"users": {statement: `SELECT u.id,u.email,u.name,u.admin,su.user_id IS NOT NULL AS suspended,
			sc.policy AS spaceCreation,sc.global_allowed AS membersCanCreateSpaces
			FROM users u JOIN space_creation_access sc ON sc.user_id=u.id
			LEFT JOIN suspended_users su ON su.user_id=u.id ORDER BY u.id`},
		"groups":  {statement: "SELECT id,name FROM groups ORDER BY id"},
		"members": {statement: "SELECT group_id,user_id FROM group_users"},
		"spaces":  {statement: spacesWithAdministrator + " ORDER BY id"},

		"pendingSignups": {statement: "SELECT id,email,name,created FROM pending_signups ORDER BY id"},
		"invitations": {statement: `SELECT i.id,i.email,i.admin,i.expires,
			(SELECT group_concat(g.name, '、') FROM invitation_groups ig JOIN groups g ON g.id=ig.group_id
			WHERE ig.invitation_id=i.id) AS groups
			FROM member_invitations i WHERE i.expires>unixepoch()
			AND NOT EXISTS(SELECT 1 FROM users WHERE email=i.email) ORDER BY i.id DESC`},
		"spaceLog":  {statement: `SELECT e.created,e.action,e.detail AS spaceName,u.name AS actor,u.id IN (SELECT user_id FROM suspended_users) AS suspended FROM space_events e JOIN users u ON u.id=e.actor WHERE action IN ('trashSpace','restoreSpace','purgeSpace') ORDER BY e.id DESC LIMIT 50`},
		"retention": {statement: "SELECT immediate FROM space_retention"},
		"spaceTrash": {statement: spaceMetadata + `,t.expires_at AS expiresAt,i.created AS deletedAt,u.name AS deletedBy,EXISTS(SELECT 1 FROM suspended_users WHERE user_id=i.actor) AS deletedBySuspended
 FROM space_trash t JOIN spaces s ON s.id=t.space_id JOIN space_profiles pr ON pr.space_id=s.id
 LEFT JOIN space_trash_info i ON i.space_id=s.id LEFT JOIN users u ON u.id=i.actor ORDER BY t.expires_at,s.id`},
		"spaceDeletions": {statement: spaceDeletionDetails + " ORDER BY d.id"},
	})
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if warning != "" {
		response := map[string]any{"mailWarning": warning}
		for key, records := range data {
			response[key] = records
		}
		write(w, http.StatusOK, response)
		return nil
	}
	write(w, http.StatusOK, data)
	return nil
}

type settingsQuery struct {
	statement string
	args      []any
}

func readSettings(db reader, queries map[string]settingsQuery) (map[string][]map[string]any, error) {
	data := make(map[string][]map[string]any, len(queries))
	for key, query := range queries {
		rows, err := db.Query(query.statement, query.args...)
		if err != nil {
			return nil, err
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return nil, err
		}
		data[key] = []map[string]any{}
		for rows.Next() {
			values := make([]any, len(columns))
			args := make([]any, len(columns))
			for i := range args {
				args[i] = &values[i]
			}
			if err = rows.Scan(args...); err != nil {
				rows.Close()
				return nil, err
			}
			row := map[string]any{}
			for i, name := range columns {
				if name == "suspended" || name == "deletedBySuspended" || name == "membersCanCreateSpaces" {
					row[name] = values[i] == int64(1)
				} else {
					row[name] = values[i]
				}
			}
			data[key] = append(data[key], row)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return data, nil
}
func (s *Server) adminChange(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in struct {
		Name, Email                    string
		Action, DefaultRole, Role      string
		Preview                        string
		User, Group, Space, Invitation int64
		SignupRequest                  int64
		SpaceCreation                  string
		Groups                         []int64
		Immediate, Remove              bool
		Suspended                      *bool
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	var err error
	switch in.Action {
	case "invite":
		err = s.inviteMember(r, u.ID, in.Email, in.Role, in.Groups)
		var delivery invitationDeliveryError
		if errors.As(err, &delivery) {
			return s.adminListWithWarning(w, r, u, u.lang.text("邀请已保存，可手动审批。邮件发送失败：")+u.lang.text(delivery.Error()))
		}
	case "approveInvitation":
		return s.approveInvitation(w, r, u.ID, in.Invitation, in.Name)
	case "revokeInvitation":
		err = s.revokeInvitation(r, u.ID, in.Invitation)
	case "approveSignup", "declineSignup":
		err = s.reviewSignup(r, u.ID, in.SignupRequest, in.Action == "approveSignup")
	case "role":
		err = s.changeMemberRole(r, u.ID, in.User, in.Role)
	case "spaceCreation":
		err = s.changeMemberSpaceCreation(r, u.ID, in.User, in.SpaceCreation)
	case "resetPassword":
		if in.User == u.ID {
			return problem{400, "请在个人设置中修改密码"}
		}
		return s.resetMemberPassword(w, r, u.ID, in.User)
	case "status":
		if in.Suspended == nil {
			return problem{400, "请选择成员的账号状态"}
		}
		err = s.changeMemberStatus(r, u.ID, in.User, *in.Suspended)
	case "retention":
		err = s.changeWorkspaceSetting(r, u.ID, "settings.spaceRetention", "immediate", "UPDATE space_retention SET immediate=?1 WHERE immediate<>?1", in.Immediate)
	case "group":
		if strings.TrimSpace(in.Name) == "" {
			return problem{400, "请输入用户组名称"}
		}
		tx, e := s.db.BeginTx(r.Context(), nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
			return err
		}
		var id int64
		if err = tx.QueryRow("INSERT INTO groups(name) VALUES(?) RETURNING id", strings.TrimSpace(in.Name)).Scan(&id); err != nil {
			return err
		}
		if err = recordOperation(tx, u.ID, 0, id, "group", "group.create", "name"); err != nil {
			return err
		}
		err = tx.Commit()
	case "member":
		err = s.changeGroupMembership(r, u.ID, in.Group, in.User, in.Remove)
	case "space", "spaceAdmin", "spaceMember":
		return problem{403, "请通过空间设置管理已加入的空间"}
	default:
		return problem{400, "未知管理操作"}
	}
	if err != nil {
		return err
	}
	return s.adminList(w, r, u)
}

func (s *Server) changeGroupMembership(r *http.Request, actor, group, member int64, remove bool) error {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, actor, true); err != nil {
		return err
	}
	if actor == member {
		var affected bool
		if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM page_group_grants WHERE group_id=?)`, group).Scan(&affected); err != nil {
			return err
		}
		if affected {
			return problem{403, "请其他工作区管理员调整你在授权组中的成员身份"}
		}
	}
	before, err := (shareAccessChange{user: member, group: group}).capture(tx)
	if err != nil {
		return err
	}
	statement := "INSERT OR IGNORE INTO group_users VALUES(?,?)"
	if remove {
		statement = "DELETE FROM group_users WHERE group_id=? AND user_id=?"
	}
	result, err := tx.Exec(statement, group, member)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	const affected = `WITH affected(space_id) AS (
 SELECT DISTINCT p.space_id FROM pages p JOIN page_group_grants g ON p.id=g.page_id WHERE g.group_id=?1
) `
	if _, err = tx.Exec(affected+`INSERT INTO space_events(space_id,actor,subject,action,detail)
 SELECT space_id,?2,?3,CASE WHEN ?4 THEN 'groupRemove' ELSE 'groupAdd' END,(SELECT name FROM groups WHERE id=?1)
 FROM affected`, group, actor, member, remove); err != nil {
		return err
	}
	if _, err = tx.Exec(affected+`INSERT INTO activity_alerts(user_id,actor_id,space_id,kind,title,detail)
 SELECT a.user_id,?2,s.id,'spaceUpdate',s.name,'授权组成员已变动，请在空间最近操作中查看'
 FROM affected x JOIN active_spaces s ON s.id=x.space_id JOIN active_managers a ON a.space_id=s.id
 JOIN space_memberships m ON m.space_id=s.id AND m.user_id=?3`, group, actor, member); err != nil {
		return err
	}
	if err = revokeChangedShares(tx, 0, before); err != nil {
		return err
	}
	if err = refreshAffectedAccess(tx, 0, verificationScope{owner: member}); err != nil {
		return err
	}
	action := "group.add"
	if remove {
		action = "group.remove"
	}
	if err = recordOperation(tx, actor, 0, group, "group", action, fmt.Sprintf("user#%d", member)); err != nil {
		return err
	}
	return tx.Commit()
}
