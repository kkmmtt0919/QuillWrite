package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"writing-workbench/internal/auth"
	"writing-workbench/internal/materials"
	"writing-workbench/internal/ocr"
	"writing-workbench/internal/store"
	"writing-workbench/internal/writing"
)

type materialProcessor struct {
	membership *store.SQLite
	repo       materials.Repository
	ocr        *ocr.Client
	mu         sync.Mutex
	inflight   map[string]chan struct{}
	guard      func(string, string, func() error) error
}

func parseMaterialUpload(w http.ResponseWriter, r *http.Request) {
	(&materialProcessor{}).serve(w, r, "", "", false)
}

func (p *materialProcessor) serve(w http.ResponseWriter, r *http.Request, owner, cid string, refs bool) {
	started := time.Now()
	r.Body = http.MaxBytesReader(w, r.Body, materials.MaxRequestBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "请使用文件上传方式提交附件。", 400)
		return
	}
	type upload struct {
		name, format string
		data         []byte
		cloud        bool
	}
	var files []upload
	total, parts := 0, 0
	for {
		part, e := reader.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil {
			uploadReadError(w, e)
			return
		}
		parts++
		if parts > materials.MaxFiles {
			part.Close()
			http.Error(w, "每次最多添加 5 个文件。", 413)
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			part.Close()
			http.Error(w, "请在 files 字段提交文件。", 400)
			return
		}
		name := part.FileName()
		data, e := io.ReadAll(io.LimitReader(part, materials.MaxFileBytes+1))
		part.Close()
		if e != nil {
			uploadReadError(w, e)
			return
		}
		if len(data) > materials.MaxFileBytes {
			http.Error(w, fmt.Sprintf("文件 %q 超过单文件 20 MiB 限制。", name), 413)
			return
		}
		total += len(data)
		if total > materials.MaxTotalBytes {
			http.Error(w, "文件合计不能超过 50 MiB。", 413)
			return
		}
		files = append(files, upload{name: name, data: data})
	}
	if len(files) == 0 {
		http.Error(w, "请选择文件。", 422)
		return
	}
	log.Printf("material_upload files=%d bytes=%d upload_ms=%d", len(files), total, time.Since(started).Milliseconds())
	// Text chunks preserve the exact pasted text, including whitespace and BOMs.
	// They are only accepted as scoped references and never sent to OCR.
	textPart := refs && r.URL.Query().Get("text_part") == "1"
	if !textPart && p.membership != nil {
		if err := checkFiles(p.membership, auth.CurrentUser(r.Context()), len(files)); err != nil {
			quotaHTTP(w, err)
			return
		}
	}
	if textPart && len(files) != 1 {
		http.Error(w, "请逐段提交文本。", 422)
		return
	}
	// Validate the whole batch before making any paid requests.
	for i := range files {
		f := &files[i]
		if textPart {
			if !strings.EqualFold(path.Ext(f.name), ".txt") || len(f.data) == 0 || !utf8.Valid(f.data) || bytes.ContainsRune(f.data, 0) {
				http.Error(w, "文本片段无效。", 422)
				return
			}
			f.format = "text_part"
			continue
		}
		f.format, f.cloud, err = materials.Route(f.name, f.data)
		if err != nil {
			status := 422
			if errors.Is(err, materials.ErrUnsupported) {
				status = 415
			}
			if errors.Is(err, materials.ErrTooLarge) {
				status = 413
			}
			http.Error(w, fmt.Sprintf("文件 %q：%v", f.name, err), status)
			return
		}
	}
	var legacy []writing.Material
	var result []materials.Reference
	for _, f := range files {
		sum := sha256.Sum256(f.data)
		hash := "v1:" + f.format + ":" + hex.EncodeToString(sum[:])
		ref, e := p.extract(r.Context(), owner, cid, hash, f.name, f.format, f.cloud, f.data, refs)
		if e != nil {
			var quota *store.QuotaError
			if errors.As(e, &quota) {
				membershipError(w, e)
				return
			}
			log.Printf("material_parse format=%s failure=%s", f.format, materialFailure(e))
			http.Error(w, fmt.Sprintf("文件 %q：%v", f.name, e), 422)
			return
		}
		result = append(result, ref)
		legacy = append(legacy, writing.Material{Name: ref.Name, Text: ref.Text})
	}
	w.Header().Set("Content-Type", "application/json")
	if refs {
		_ = json.NewEncoder(w).Encode(map[string]any{"materials": result})
	} else {
		count := 0
		for _, m := range legacy {
			count += writing.MaterialCharacters(m.Text)
		}
		w.Header().Set("X-Material-Characters", fmt.Sprint(count))
		_ = json.NewEncoder(w).Encode(map[string]any{"materials": legacy})
	}
}

func uploadReadError(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		http.Error(w, "上传数据超过允许的大小。", 413)
	} else {
		http.Error(w, "文件上传数据不完整，请重试。", 400)
	}
}

func (p *materialProcessor) extract(ctx context.Context, owner, cid, hash, name, format string, cloud bool, data []byte, refs bool) (materials.Reference, error) {
	if refs && p.repo != nil {
		key := owner + "\x00" + hash
		for {
			p.mu.Lock()
			if p.inflight == nil {
				p.inflight = map[string]chan struct{}{}
			}
			if ch, ok := p.inflight[key]; ok {
				p.mu.Unlock()
				select {
				case <-ch:
					continue
				case <-ctx.Done():
					return materials.Reference{}, ctx.Err()
				}
			}
			ch := make(chan struct{})
			p.inflight[key] = ch
			p.mu.Unlock()
			defer func() { p.mu.Lock(); delete(p.inflight, key); close(ch); p.mu.Unlock() }()
			break
		}
		old, e := p.repo.FindMaterial(ctx, owner, cid, hash)
		if e == nil && old.Name == name {
			return old, nil
		}
		if e != nil && !errors.Is(e, materials.ErrReference) {
			return materials.Reference{}, errors.New("材料缓存读取失败")
		}
		if e == nil {
			old.Name = name
			return p.saveReference(ctx, old, owner, cid, hash)
		}
		if shared, ok := p.repo.(interface {
			FindMaterialByHash(context.Context, string, string) (materials.Reference, error)
		}); ok {
			old, err := shared.FindMaterialByHash(ctx, owner, hash)
			if err == nil {
				old.Name = name
				return p.saveReference(ctx, old, owner, cid, hash)
			}
			if !errors.Is(err, materials.ErrReference) {
				return materials.Reference{}, errors.New("材料缓存读取失败")
			}
		}
	}
	var reservation store.Reservation
	var pageLimit, charsPerPage int
	if p.membership != nil && format != "text_part" {
		u := auth.CurrentUser(ctx)
		m, err := p.membership.Membership(u.ID, u.Role == "guest", time.Now())
		if err != nil {
			return materials.Reference{}, err
		}
		for _, plan := range m.Plans {
			if plan.Name == m.Plan {
				charsPerPage = plan.CharsPerPage
			}
		}
		if charsPerPage < 1 {
			return materials.Reference{}, store.ErrAccess
		}
		estimate := max(1, len(data))
		if cloud {
			estimate = materials.MaxPages
		}
		if format == "pptx" {
			if n, e := materials.PPTXPages(data); e == nil {
				estimate = n
			}
		}
		if format == "png" || format == "jpg" || format == "jpeg" || format == "webp" {
			estimate = 1
		}
		reservation, err = reserveFixed(p.membership, u, store.PagesQuota, estimate, true)
		if err != nil {
			return materials.Reference{}, err
		}
		pageLimit = reservation.Amount
		defer p.membership.Settle(reservation)
	}
	start := time.Now()
	var text string
	var pages int
	var err error
	switch {
	case format == "text_part":
		text = string(data)
	case cloud:
		text, pages, err = p.ocr.Recognize(ctx, name, data)
		if err == nil && format == "pptx" {
			expected, e := materials.PPTXPages(data)
			if e != nil || expected != pages {
				err = errors.New("识别页数与原幻灯片数量不一致，请检查文件后重试")
			}
		}
	case format == "xls" || format == "xlsx":
		text, err = materials.ParseSpreadsheet(name, data)
	default:
		text, err = materials.Parse(name, data)
	}
	log.Printf("material_parse format=%s cloud=%t elapsed_ms=%d failure=%s", format, cloud, time.Since(start).Milliseconds(), materialFailure(err))
	if err != nil {
		if p.membership != nil && cloud {
			_ = p.membership.RecordCost(owner, reservation.Operation, "ocr", pages, nil)
		}
		return materials.Reference{}, err
	}
	count := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	if p.membership != nil && format != "text_part" {
		if cloud {
			_ = p.membership.RecordCost(owner, reservation.Operation, "ocr", pages, nil)
		}
		if pages <= 0 {
			pages = max(1, (count+charsPerPage-1)/charsPerPage)
		}
		if pages > pageLimit {
			m, e := p.membership.Membership(owner, auth.CurrentUser(ctx).Role == "guest", time.Now())
			if e != nil {
				return materials.Reference{}, e
			}
			action := "upgrade"
			if m.Plan == "pro" {
				action = "wait"
			}
			return materials.Reference{}, &store.QuotaError{Resource: store.PagesQuota, Reason: "exhausted", ResetAt: m.Quotas[store.PagesQuota].ResetAt, Action: action}
		}
		if err := p.membership.Deliver(reservation, pages); err != nil {
			return materials.Reference{}, err
		}
	}
	ref := materials.Reference{Name: name, Format: format, Pages: pages, Characters: count, Bytes: len(data), Text: text}
	if refs {
		return p.saveReference(ctx, ref, owner, cid, hash)
	}
	return ref, nil
}

func materialFailure(err error) string {
	if err == nil {
		return "none"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "cancelled"
	}
	if errors.Is(err, materials.ErrTooLarge) {
		return "too_large"
	}
	message := err.Error()
	for _, entry := range []struct{ match, category string }{
		{"密码", "encrypted"}, {"超时", "timeout"}, {"繁忙", "busy"}, {"暂不可用", "configuration"},
		{"尚未配置", "configuration"}, {"不完整", "incomplete"}, {"缺少页面", "incomplete"}, {"未识别到文字", "no_text"},
	} {
		if strings.Contains(message, entry.match) {
			return entry.category
		}
	}
	return "invalid_or_unavailable"
}
func (p *materialProcessor) saveReference(ctx context.Context, r materials.Reference, owner, cid, hash string) (materials.Reference, error) {
	if p.repo == nil {
		return r, errors.New("材料存储不可用")
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return r, err
	}
	r.ID = hex.EncodeToString(id[:])
	r.Owner = owner
	r.Conversation = cid
	r.Hash = hash
	r.Expires = time.Now().Add(24 * time.Hour)
	save := func() error { return p.repo.PutMaterial(ctx, r) }
	var err error
	if p.guard != nil {
		err = p.guard(owner, cid, save)
	} else {
		err = save()
	}
	if err != nil {
		return r, errors.New("材料保存失败或对话已删除，请重试")
	}
	return r, nil
}
