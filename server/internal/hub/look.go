package hub

import (
	"io"

	"inkalibi/internal/look"
	"inkalibi/internal/proto"
	"inkalibi/internal/store"
)

// LookView is the public client look (GET /api/look).
func (h *Hub) LookView() look.View {
	return look.BuildView(h.config().Look, h.cfg.Sounds)
}

// lookMsg returns the encoded {t:"look"} message (sent after every welcome).
func (h *Hub) lookMsg() []byte {
	if b := h.lookCache.Load(); b != nil {
		return *b
	}
	return h.refreshLook()
}

// refreshLook re-encodes the look message from the current config and packs.
func (h *Hub) refreshLook() []byte {
	b := proto.LookMsg(h.LookView())
	h.lookCache.Store(&b)
	return b
}

// lookChanged re-encodes the look and sends it to every socket. Callers hold lookMu.
func (h *Hub) lookChanged() {
	h.broadcastAll(h.refreshLook())
}

// LookAdmin implements AdminOps.
func (h *Hub) LookAdmin() look.Admin {
	return look.BuildAdmin(h.config().Look, h.cfg.Sounds)
}

// SetLook implements AdminOps: nil fields are left unchanged; every given
// field is validated before anything is applied.
func (h *Hub) SetLook(avatarStyle, animation, soundPack *string) error {
	if avatarStyle != nil && !look.ValidStyle(*avatarStyle) {
		return look.ErrBadStyle
	}
	if animation != nil && !look.ValidAnimation(*animation) {
		return look.ErrBadAnim
	}
	h.lookMu.Lock()
	defer h.lookMu.Unlock()
	if soundPack != nil && *soundPack != look.Builtin && (h.cfg.Sounds == nil || !h.cfg.Sounds.Has(*soundPack)) {
		return look.ErrUnknownPack
	}
	h.updateConfig(func(c *store.Config) {
		c.Look = look.Normalize(c.Look, h.cfg.Sounds)
		if avatarStyle != nil {
			c.Look.AvatarStyle = *avatarStyle
		}
		if animation != nil {
			c.Look.Animation = *animation
		}
		if soundPack != nil {
			c.Look.SoundPack = *soundPack
		}
	})
	h.lookChanged()
	return nil
}

// CreateSoundPack implements AdminOps.
func (h *Hub) CreateSoundPack(name string) (string, error) {
	if h.cfg.Sounds == nil {
		return "", look.ErrNoStorage
	}
	h.lookMu.Lock()
	defer h.lookMu.Unlock()
	id, err := h.cfg.Sounds.Create(name)
	if err != nil {
		return "", err
	}
	h.lookChanged()
	return id, nil
}

// PutSound implements AdminOps.
func (h *Hub) PutSound(pack, event string, data []byte) error {
	if h.cfg.Sounds == nil {
		return look.ErrNoStorage
	}
	h.lookMu.Lock()
	defer h.lookMu.Unlock()
	if err := h.cfg.Sounds.Put(pack, event, data); err != nil {
		return err
	}
	h.lookChanged()
	return nil
}

// PutSoundZip implements AdminOps. Reading a large body can take minutes,
// so lookMu is taken only to broadcast the result; Packs serialises its own
// manifest changes (a pack deleted meanwhile makes the upload fail cleanly).
func (h *Hub) PutSoundZip(pack string, body io.Reader) (look.ZipResult, error) {
	if h.cfg.Sounds == nil {
		return look.ZipResult{}, look.ErrNoStorage
	}
	res, err := h.cfg.Sounds.PutZipFrom(pack, body)
	if err != nil {
		return res, err
	}
	h.lookMu.Lock()
	defer h.lookMu.Unlock()
	h.lookChanged()
	return res, nil
}

// DeleteSound implements AdminOps. Deleting the active pack switches the
// look back to "builtin".
func (h *Hub) DeleteSound(pack, event string) error {
	if h.cfg.Sounds == nil {
		return look.ErrNoStorage
	}
	h.lookMu.Lock()
	defer h.lookMu.Unlock()
	if err := h.cfg.Sounds.Delete(pack, event); err != nil {
		return err
	}
	if event == "" && h.config().Look.SoundPack == pack {
		h.updateConfig(func(c *store.Config) { c.Look.SoundPack = look.Builtin })
	}
	h.lookChanged()
	return nil
}
