package knovia

import (
	"database/sql"
	"regexp"
	"strings"
)

// Existing subscriptions inherit the original webhook destination on upgrade.
func upgradeGroupChannels(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for table, column := range map[string]string{"group_hooks": "default_channel", "group_subscriptions": "channel"} {
		var present bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", table, column).Scan(&present); err != nil {
			return err
		}
		if !present {
			if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// A group destination must be a single channel. In particular, Mattermost
// treats @user and pairs of user IDs joined by "__" as direct messages.
var channelName = regexp.MustCompile(`^[\p{L}\p{N}_.-]{1,128}$`)
var badChannel = problem{400, "请填写单个频道名，可带 #，不能填写私信用户、网址或多个频道"}

func groupChannel(platform, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", nil
	}
	v = strings.TrimPrefix(v, "#")
	if (platform != "mattermost" && platform != "rocketchat") || !channelName.MatchString(v) || strings.Trim(v, "-_.") == "" || platform == "mattermost" && strings.Contains(v, "__") {
		return "", badChannel
	}
	return v, nil
}

func effectiveChannel(override, fallback string) string {
	if override != "" {
		return override
	}
	return fallback
}

// Advancing the subscription revision cancels queued and failed messages
// before they could be delivered to a newly inherited destination.
func setDefaultChannel(tx *sql.Tx, key, channel string) error {
	result, err := tx.Exec("UPDATE group_hooks SET default_channel=?,revision=revision+1 WHERE key=? AND default_channel<>?", channel, key, channel)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.Exec("UPDATE group_subscriptions SET revision=revision+1 WHERE key=? AND channel=''", key)
	return err
}
