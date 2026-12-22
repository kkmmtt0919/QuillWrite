package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"writing-workbench/internal/materials"
)

func (s *SQLite) PutMaterial(ctx context.Context, r materials.Reference) error {
	exp := int64(0)
	if !r.Expires.IsZero() {
		exp = r.Expires.Unix()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO material_refs(id,owner_id,conversation_id,content_hash,name,format,pages,characters,size_bytes,body,expires) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, r.ID, r.Owner, r.Conversation, r.Hash, r.Name, r.Format, r.Pages, r.Characters, r.Bytes, r.Text, exp)
	if err == nil {
		_, _ = s.db.ExecContext(ctx, "DELETE FROM material_refs WHERE expires>0 AND expires<?", time.Now().Unix())
	}
	return err
}
func scanMaterial(row *sql.Row) (materials.Reference, error) {
	var r materials.Reference
	var exp int64
	err := row.Scan(&r.ID, &r.Owner, &r.Conversation, &r.Hash, &r.Name, &r.Format, &r.Pages, &r.Characters, &r.Bytes, &r.Text, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return r, materials.ErrReference
	}
	if exp != 0 {
		r.Expires = time.Unix(exp, 0)
	}
	return r, err
}

const materialColumns = "id,owner_id,conversation_id,content_hash,name,format,pages,characters,size_bytes,body,expires"

func (s *SQLite) FindMaterial(ctx context.Context, owner, cid, hash string) (materials.Reference, error) {
	return scanMaterial(s.db.QueryRowContext(ctx, "SELECT "+materialColumns+" FROM material_refs WHERE owner_id=? AND conversation_id=? AND content_hash=? AND (expires=0 OR expires>?) LIMIT 1", owner, cid, hash, time.Now().Unix()))
}
func (s *SQLite) FindMaterialByHash(ctx context.Context, owner, hash string) (materials.Reference, error) {
	return scanMaterial(s.db.QueryRowContext(ctx, "SELECT "+materialColumns+" FROM material_refs WHERE owner_id=? AND content_hash=? AND (expires=0 OR expires>?) LIMIT 1", owner, hash, time.Now().Unix()))
}
func (s *SQLite) GetMaterial(ctx context.Context, owner, cid, id string) (materials.Reference, error) {
	return scanMaterial(s.db.QueryRowContext(ctx, "SELECT "+materialColumns+" FROM material_refs WHERE owner_id=? AND conversation_id=? AND id=? AND (expires=0 OR expires>?)", owner, cid, id, time.Now().Unix()))
}
func (s *SQLite) KeepMaterial(ctx context.Context, owner, cid, id string) error {
	res, e := s.db.ExecContext(ctx, "UPDATE material_refs SET expires=0 WHERE owner_id=? AND conversation_id=? AND id=? AND (expires=0 OR expires>?)", owner, cid, id, time.Now().Unix())
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return materials.ErrReference
	}
	return nil
}
func (s *SQLite) DeleteMaterials(ctx context.Context, owner, cid string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM material_refs WHERE owner_id=? AND conversation_id=?", owner, cid)
	return err
}
