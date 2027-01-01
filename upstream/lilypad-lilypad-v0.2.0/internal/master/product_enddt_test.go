package master

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestPackListEndDatetime checks that the productlist payload carries the
// end_datetime countdown-banner gate: non-empty for packs with a real
// (override or dated master) window, empty for account-relative packs.
func TestPackListEndDatetime(t *testing.T) {
	d := &Data{files: map[string]*File{}}
	rows := []Row{
		{"id": 115004356, "label": "com.heavenburnsred.pack211", "type": 1,
			"name": "ハロウィン プレミアムパックA", "debugHC": 10000,
			"releaseLabel": "release.pack_Halloween2026"},
		{"id": 115093011, "label": "com.heavenburnsred.startdash", "type": 1,
			"name": "スタートダッシュパック", "debugHC": 4900,
			"releaseLabel": "release.pack_limited07_old"},
	}
	d.files["MasterGamelibProduct"] = &File{Items: rows, ByID: map[int64]Row{
		115004356: rows[0], 115093011: rows[1],
	}}
	d.files["MasterRelease"] = &File{Items: []Row{
		{"id": 1, "label": "release.pack_Halloween2026", "openAt": "", "closeAt": ""},
		{"id": 2, "label": "release.pack_Halloween2026_home",
			"openAt": "2026/10/16 02:00:00", "closeAt": "2026/10/28 01:59:59"},
		{"id": 3, "label": "release.pack_limited07_old", "openAt": "", "closeAt": ""},
	}}
	d.SetShopPacks([]ProductSKU{
		{ProductID: "115004356", Price: 10000, Consumable: 1},
		{ProductID: "115093011", Price: 4900, Consumable: 1},
	})
	d.SetPackOverridesPath(filepath.Join(t.TempDir(), "shop-pack-overrides.json"))
	// 356 已过期（_home 10/28 截止）→ 强开让它上架，但无自定义窗口 → end_datetime 取 master 日期
	if err := d.SetPackOverride(115004356, "open", "", ""); err != nil {
		t.Fatal(err)
	}
	list := d.ProductList(1793600000)
	found := map[string]string{}
	for _, row := range list {
		pid, _ := row["product_id"].(string)
		end, _ := row["end_datetime"].(string)
		found[pid] = end
	}
	// 356：master 日期窗（UTC0）+9h 转成 JST 墙钟下发（客户端本地解析=真实截止）
	if got := found["115004356"]; got != "2026/10/28 10:59:59" {
		t.Fatalf("356 end_datetime = %q want 2026/10/28 10:59:59", got)
	}
	// startdash（账号相对窗）：保持空，截止由客户端插件 GetCloseAt 提供
	if got := found["115093011"]; got != "" {
		t.Fatalf("115093011 end_datetime = %q want empty", got)
	}
	// 有限_datetime 恒为空（两个都非空会让客户端完全不渲染横幅）
	for _, row := range list {
		if ld, _ := row["limited_datetime"].(string); ld != "" {
			t.Fatalf("limited_datetime must stay empty, got %q", ld)
		}
	}
	if !strings.Contains("", "") {
		t.Fatal("unreachable")
	}
}
