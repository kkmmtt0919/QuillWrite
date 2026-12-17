package store

import (
	"database/sql"
	"errors"
	"strings"
)

// WebEnabled defaults to true for every account. Provider availability is a
// separate condition and never changes the saved preference.
func (s *SQLite) WebEnabled(owner string) (bool, error) {
	if owner == "" {
		return false, errors.New("缺少用户身份")
	}
	var enabled bool
	err := s.db.QueryRow(`SELECT enabled FROM user_web_settings WHERE owner_id=?`, owner).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return enabled, err
}

func (s *SQLite) SaveWebEnabled(owner string, enabled bool) error {
	if owner == "" {
		return errors.New("缺少用户身份")
	}
	_, err := s.db.Exec(`INSERT INTO user_web_settings(owner_id,enabled) VALUES(?,?) ON CONFLICT(owner_id) DO UPDATE SET enabled=excluded.enabled`, owner, enabled)
	return err
}

// SourceCredibility reads legacy manual reviews. Web research ranking does not use it.
// Existing review records are retained for compatibility.
func (s *SQLite) SourceCredibility(owner, domain string) (float64, error) {
	if owner == "" || strings.TrimSpace(domain) == "" {
		return 0.5, nil
	}
	var verified, refuted int
	err := s.db.QueryRow(`SELECT verified_count,refuted_count FROM source_credibility WHERE owner_id=? AND domain=?`, owner, strings.ToLower(domain)).Scan(&verified, &refuted)
	if errors.Is(err, sql.ErrNoRows) {
		return 0.5, nil
	}
	if err != nil {
		return 0.5, err
	}
	return float64(verified+2) / float64(verified+refuted+4), nil
}

// ReviewSource records one explicit user verdict per URL. Revisiting the same
// URL changes its verdict rather than inflating the domain's history counts.
func (s *SQLite) ReviewSource(owner, domain, sourceURL, verdict string) (float64, error) {
	if owner == "" || strings.TrimSpace(domain) == "" || strings.TrimSpace(sourceURL) == "" {
		return 0.5, errors.New("来源身份或地址无效")
	}
	domain = strings.ToLower(domain)
	var value int
	switch verdict {
	case "verified":
		value = 1
	case "refuted":
		value = -1
	case "clear":
	default:
		return 0.5, errors.New("核验结果无效")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0.5, err
	}
	defer tx.Rollback()
	var oldDomain string
	err = tx.QueryRow(`SELECT domain FROM source_reviews WHERE owner_id=? AND url=?`, owner, sourceURL).Scan(&oldDomain)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0.5, err
	}
	if verdict == "clear" {
		_, err = tx.Exec(`DELETE FROM source_reviews WHERE owner_id=? AND url=?`, owner, sourceURL)
	} else {
		_, err = tx.Exec(`INSERT INTO source_reviews(owner_id,url,domain,verdict) VALUES(?,?,?,?) ON CONFLICT(owner_id,url) DO UPDATE SET domain=excluded.domain,verdict=excluded.verdict,reviewed_at=CURRENT_TIMESTAMP`, owner, sourceURL, domain, value)
	}
	if err != nil {
		return 0.5, err
	}
	affectedDomains := []string{domain}
	if oldDomain != "" && oldDomain != domain {
		affectedDomains = append(affectedDomains, oldDomain)
	}
	for _, affected := range affectedDomains {
		var passed, failed int
		if err := tx.QueryRow(`SELECT COUNT(*) FILTER (WHERE verdict=1),COUNT(*) FILTER (WHERE verdict=-1) FROM source_reviews WHERE owner_id=? AND domain=?`, owner, affected).Scan(&passed, &failed); err != nil {
			return 0.5, err
		}
		if _, err := tx.Exec(`INSERT INTO source_credibility(owner_id,domain,verified_count,refuted_count) VALUES(?,?,?,?) ON CONFLICT(owner_id,domain) DO UPDATE SET verified_count=excluded.verified_count,refuted_count=excluded.refuted_count`, owner, affected, passed, failed); err != nil {
			return 0.5, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0.5, err
	}
	return s.SourceCredibility(owner, domain)
}
