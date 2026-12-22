package materials

import (
	"context"
	"errors"
	"time"
)

var ErrReference = errors.New("材料不存在、已过期或不属于当前对话")

type Reference struct {
	ID           string    `json:"id"`
	Owner        string    `json:"-"`
	Conversation string    `json:"-"`
	Hash         string    `json:"-"`
	Name         string    `json:"name"`
	Format       string    `json:"format"`
	Pages        int       `json:"pages,omitempty"`
	Characters   int       `json:"characters"`
	Bytes        int       `json:"bytes"`
	Text         string    `json:"-"`
	Expires      time.Time `json:"-"`
}

type Repository interface {
	PutMaterial(context.Context, Reference) error
	FindMaterial(context.Context, string, string, string) (Reference, error)
	GetMaterial(context.Context, string, string, string) (Reference, error)
	KeepMaterial(context.Context, string, string, string) error
	DeleteMaterials(context.Context, string, string) error
}
