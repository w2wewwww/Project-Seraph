package master

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type ExchangeOverride = EventOverride

const exchangeOverrideMax = 4096
const exchangeOverrideFileMax = 1 << 20

type exchangeOverrideDocument struct {
	Version   int                         `json:"version"`
	Overrides map[string]ExchangeOverride `json:"overrides"`
}

func (d *Data) SetExchangeOverridesPath(path string) {
	if d == nil {
		return
	}
	d.exchangeOvMu.Lock()
	defer d.exchangeOvMu.Unlock()
	d.exchangeOverridesPath = path
	d.exchangeOverrides = nil
	d.exchangeOverridesMT = time.Time{}
	d.exchangeOverridesSize = 0
}

func validateExchangeOverride(ov ExchangeOverride) (ExchangeOverride, error) {
	switch ov.Mode {
	case EventOverrideAuto, EventOverrideOpen, EventOverrideClosed:
		if ov.OpenAt != "" || ov.CloseAt != "" {
			return ov, errors.New("times are only valid for window mode")
		}
	case EventOverrideWindow:
		if ov.OpenAt == "" && ov.CloseAt == "" {
			return ov, errors.New("openAt or closeAt required for window mode")
		}
		for _, bound := range []*string{&ov.OpenAt, &ov.CloseAt} {
			if *bound == "" {
				continue
			}
			canonical, ok := NormalizeWindowTime(*bound)
			if !ok {
				return ov, errors.New("invalid JST window time")
			}
			*bound = canonical
		}
		open, hasOpen := ParseWindowTime(ov.OpenAt)
		closeAt, hasClose := ParseWindowTime(ov.CloseAt)
		if hasOpen && hasClose && closeAt.Before(open) {
			return ov, errors.New("closeAt must not precede openAt")
		}
	default:
		return ov, errors.New("unknown exchange override mode")
	}
	return ov, nil
}

// SetExchangeOverride persists a copy before publishing it. A failed write or
// malformed externally edited file cannot silently change the active schedule.
func (d *Data) SetExchangeOverride(label, mode, openAt, closeAt string) error {
	canonical, ok := d.ExchangeShopLabel(label)
	if !ok {
		return errors.New("unknown exchange shop")
	}
	ov, err := validateExchangeOverride(ExchangeOverride{Mode: mode, OpenAt: openAt, CloseAt: closeAt})
	if err != nil {
		return err
	}
	d.exchangeOvMu.Lock()
	defer d.exchangeOvMu.Unlock()
	if d.exchangeOverridesPath == "" {
		return errors.New("exchangeOverridesFile not configured")
	}
	if err := d.loadExchangeOverridesLocked(); err != nil {
		return err
	}
	next := make(map[string]ExchangeOverride, len(d.exchangeOverrides)+1)
	for key, value := range d.exchangeOverrides {
		next[key] = value
	}
	if mode == EventOverrideAuto {
		delete(next, canonical)
	} else {
		if _, exists := next[canonical]; !exists && len(next) >= exchangeOverrideMax {
			return errors.New("too many exchange overrides")
		}
		next[canonical] = ov
	}
	raw, err := json.MarshalIndent(exchangeOverrideDocument{Version: 1, Overrides: next}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.exchangeOverridesPath), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(d.exchangeOverridesPath), ".exchange-overrides-*.tmp")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer os.Remove(temp)
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(temp, d.exchangeOverridesPath); err != nil {
		return err
	}
	d.exchangeOverrides = next
	d.exchangeOverridesMT = time.Time{}
	d.exchangeOverridesSize = 0
	return nil
}

func (d *Data) exchangeOverridesSnapshot() (map[string]ExchangeOverride, error) {
	d.exchangeOvMu.Lock()
	defer d.exchangeOvMu.Unlock()
	if err := d.loadExchangeOverridesLocked(); err != nil {
		return nil, err
	}
	out := make(map[string]ExchangeOverride, len(d.exchangeOverrides))
	for label, ov := range d.exchangeOverrides {
		out[label] = ov
	}
	return out, nil
}

func (d *Data) loadExchangeOverridesLocked() error {
	if d.exchangeOverridesPath == "" {
		return nil
	}
	info, err := os.Stat(d.exchangeOverridesPath)
	if errors.Is(err, os.ErrNotExist) {
		d.exchangeOverrides = map[string]ExchangeOverride{}
		d.exchangeOverridesMT = time.Time{}
		d.exchangeOverridesSize = 0
		return nil
	}
	if err != nil {
		return fmt.Errorf("exchange overrides unavailable: %w", err)
	}
	if info.ModTime().Equal(d.exchangeOverridesMT) && info.Size() == d.exchangeOverridesSize && d.exchangeOverrides != nil {
		return nil
	}
	file, err := os.Open(d.exchangeOverridesPath)
	if err != nil {
		return err
	}
	defer file.Close()
	decoder := json.NewDecoder(io.LimitReader(file, exchangeOverrideFileMax+1))
	decoder.DisallowUnknownFields()
	var doc exchangeOverrideDocument
	if info.Size() > exchangeOverrideFileMax {
		return errors.New("exchange overrides file too large")
	}
	if err := decoder.Decode(&doc); err != nil {
		return fmt.Errorf("invalid exchange overrides: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("exchange overrides must contain one JSON document")
	}
	if doc.Version != 1 || len(doc.Overrides) > exchangeOverrideMax {
		return errors.New("unsupported exchange overrides document")
	}
	next := make(map[string]ExchangeOverride, len(doc.Overrides))
	for label, value := range doc.Overrides {
		if !validExchangeLabel(label) {
			return errors.New("invalid exchange override label")
		}
		ov, err := validateExchangeOverride(value)
		if err != nil {
			return err
		}
		if ov.Mode != EventOverrideAuto {
			next[label] = ov
		}
	}
	d.exchangeOverrides, d.exchangeOverridesMT, d.exchangeOverridesSize = next, info.ModTime(), info.Size()
	return nil
}
