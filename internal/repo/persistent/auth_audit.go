package persistent

import (
	"errors"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"main/internal/entity"
	"strings"
	"unicode"
)

type AuthAudit struct {
	PasswordAccounts   int `json:"passwordAccounts"`
	TelegramCandidates int `json:"telegramCandidates"`
	Ambiguous          int `json:"ambiguous"`
	UnmappedNumeric    int `json:"unmappedNumeric"`
}

func ReadAuthAudit(db *gorm.DB) (AuthAudit, error) {
	var report AuthAudit
	decisions := map[uuid.UUID]bool{}
	if db.Migrator().HasTable(&entity.AuthMigrationDecision{}) {
		var rows []entity.AuthMigrationDecision
		if err := db.Find(&rows).Error; err != nil {
			return report, err
		}
		for _, r := range rows {
			decisions[r.UserID] = true
		}
	}
	origins := map[uuid.UUID]bool{}
	if db.Migrator().HasTable(&entity.AuthAccount{}) {
		var rows []entity.AuthAccount
		if err := db.Where("origin IN ?", []string{"email", "telegram"}).Find(&rows).Error; err != nil {
			return report, err
		}
		for _, r := range rows {
			origins[r.UserID] = true
		}
	}
	rows, err := db.Model(&UserModel{}).Select("id,username,password").Rows()
	if err != nil {
		return report, err
	}
	defer rows.Close()
	for rows.Next() {
		var u UserModel
		if err = db.ScanRows(rows, &u); err != nil {
			return report, err
		}
		numeric := u.Username != "" && strings.IndexFunc(u.Username, func(r rune) bool { return !unicode.IsDigit(r) }) == -1
		if strings.HasPrefix(u.Password, "$2") {
			report.PasswordAccounts++
		} else if numeric && u.Password == u.Username {
			report.TelegramCandidates++
		} else if !decisions[u.ID] && !origins[u.ID] {
			report.Ambiguous++
		}
		if numeric && !decisions[u.ID] && !origins[u.ID] {
			report.UnmappedNumeric++
		}
	}
	return report, rows.Err()
}
func CheckAuthMigration(db *gorm.DB) error {
	report, err := ReadAuthAudit(db)
	if err != nil {
		return errors.New("auth: cannot verify historical identity migration")
	}
	if report.UnmappedNumeric > 0 || report.Ambiguous > 0 {
		return errors.New("auth: unresolved historical accounts; review auth-audit before production transition")
	}
	return nil
}
