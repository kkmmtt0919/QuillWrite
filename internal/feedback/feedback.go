package feedback

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const MaxDescriptionRunes = 2000

var (
	ErrInvalid  = errors.New("请填写 1 至 2000 字的描述，并选择反馈类型。")
	ErrConflict = errors.New("这次反馈的内容已变化，请重新提交。")
	requestID   = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
)

type Input struct {
	RequestID   string `json:"request_id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

func (in Input) Normalize() (Input, error) {
	in.Description = strings.TrimSpace(in.Description)
	if !requestID.MatchString(in.RequestID) || (in.Kind != "issue" && in.Kind != "suggestion") ||
		!utf8.ValidString(in.Description) || utf8.RuneCountInString(in.Description) < 1 ||
		utf8.RuneCountInString(in.Description) > MaxDescriptionRunes || strings.ContainsRune(in.Description, 0) {
		return Input{}, ErrInvalid
	}
	return in, nil
}

type Entry struct {
	ID, OwnerID, Kind, Description, CreatedAt string
}

type Repository interface {
	SaveFeedback(owner string, input Input) (Entry, error)
}
