package master

// ReleaseWindowInfo is the resolved MasterRelease window of one label, as the
// admin event schedule surface shows it.
type ReleaseWindowInfo struct {
	Found     bool   `json:"found"`
	OpenAt    string `json:"openAt"` // raw master strings (UTC wall clock)
	CloseAt   string `json:"closeAt"`
	OpenUnix  int64  `json:"openUnix"` // 0 = unbounded
	CloseUnix int64  `json:"closeUnix"`
}

// ReleaseWindow resolves a MasterRelease label's open/close times. A label
// with no rows comes back Found=false; missing bounds are unbounded (0).
// The first row carrying the label wins, matching IsOpenedFor.
func (d *Data) ReleaseWindow(label string) ReleaseWindowInfo {
	var out ReleaseWindowInfo
	rows := d.releaseRows(label)
	if len(rows) == 0 {
		return out
	}
	row := rows[0]
	out.Found = true
	out.OpenAt, _ = row["openAt"].(string)
	out.CloseAt, _ = row["closeAt"].(string)
	if t, ok := parseReleaseTime(row["openAt"]); ok {
		out.OpenUnix = t.Unix()
	}
	if t, ok := parseReleaseTime(row["closeAt"]); ok {
		out.CloseUnix = t.Unix()
	}
	return out
}
