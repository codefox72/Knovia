package wiki

import (
	"database/sql"
	"net/http"
	"strings"
)

func (s *Server) adminList(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	data, err := readSettings(tx, map[string]settingsQuery{
		"users": {statement: `SELECT u.id,u.email,u.name,u.admin,su.user_id IS NOT NULL AS suspended
			FROM users u LEFT JOIN suspended_users su ON su.user_id=u.id ORDER BY u.id`},
		"groups":         {statement: "SELECT id,name FROM groups ORDER BY id"},
		"members":        {statement: "SELECT group_id,user_id FROM group_users"},
		"spaces":         {statement: spacesWithAdministrator + " ORDER BY id"},
		"spaceDeletions": {statement: spaceDeletionDetails + " ORDER BY d.id"},
	})
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, data)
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
				if name == "suspended" {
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
		credentials
		Action, DefaultRole string
		User, Group, Space  int64
		Open, Remove        bool
		Suspended           *bool
	}
	if err := read(w, r, &in); err != nil {
		return err
	}
	var err error
	switch in.Action {
	case "user":
		err = s.addMember(r, u.ID, in.credentials)
	case "resetPassword":
		if in.User == u.ID {
			return problem{400, "请在个人设置中修改密码"}
		}
		err = s.changeMemberAccount(r, u.ID, in.User, in.Password, nil)
	case "status":
		if in.Suspended == nil {
			return problem{400, "请选择成员的账号状态"}
		}
		err = s.changeMemberAccount(r, u.ID, in.User, "", in.Suspended)
	case "group":
		if strings.TrimSpace(in.Name) == "" {
			return problem{400, "请输入用户组名称"}
		}
		_, err = s.db.Exec("INSERT INTO groups(name) VALUES(?)", strings.TrimSpace(in.Name))
	case "member":
		if in.Remove {
			_, err = s.db.Exec("DELETE FROM group_users WHERE group_id=? AND user_id=?", in.Group, in.User)
		} else {
			_, err = s.db.Exec("INSERT OR IGNORE INTO group_users VALUES(?,?)", in.Group, in.User)
		}
	case "space", "spaceAdmin":
		err = s.changeWorkspaceSpace(r, u, in.Space, spaceSettingsChange{
			Action: in.Action, Name: in.Name, DefaultRole: in.DefaultRole,
			User: in.User, Open: in.Open,
		})
	default:
		return problem{400, "未知管理操作"}
	}
	if err != nil {
		return err
	}
	return s.adminList(w, r, u)
}
