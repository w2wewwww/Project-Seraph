package main

import (
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeMasterFixture(t *testing.T, dir string, tables map[string][]row) {
	t.Helper()
	for name, rows := range tables {
		data, err := json.Marshal(file{Items: rows})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMasterCheckCurrentRewardCategories(t *testing.T) {
	for _, scenario := range []string{"supported", "missing-season", "missing-card", "unknown-category"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			tables := map[string][]row{
				"MasterItem": {}, "MasterCurrency": {}, "MasterAccessory": {}, "MasterTitleBadge": {}, "MasterTermStockItem": {},
				"MasterCard":           {{"id": 1001, "label": "new-card"}},
				"MasterArcadeArts":     {{"id": 2001, "label": "new-arts"}},
				"MasterArcadeSeason":   {{"id": 3001, "label": "new-season"}},
				"MasterHomeBackground": {{"id": 4001, "label": "new-background"}},
				"MasterMission":        {{"id": 101, "label": "new-mission", "masterRewardGroupLabel": "new-rewards"}},
				"MasterReward": {
					{"id": 1, "groupLabel": "new-rewards", "category": 9, "masterLabel": "new-card", "num": 1},
					{"id": 2, "groupLabel": "new-rewards", "category": 18, "masterLabel": "new-arts", "num": 1},
					{"id": 3, "groupLabel": "new-rewards", "category": 19, "masterLabel": "new-season", "num": 1},
					{"id": 4, "groupLabel": "new-rewards", "category": 23, "masterLabel": "new-background", "num": 1},
				},
			}
			expected := ""
			switch scenario {
			case "missing-season":
				tables["MasterArcadeSeason"] = []row{}
				expected = "missing arcade season"
			case "missing-card":
				tables["MasterCard"] = []row{}
				expected = "missing card"
			case "unknown-category":
				tables["MasterReward"] = append(tables["MasterReward"], row{"id": 5, "groupLabel": "new-rewards", "category": 777, "num": 1})
				expected = "unsupported category 777"
			}
			writeMasterFixture(t, dir, tables)
			command := exec.Command(os.Args[0], "-test.run=^TestMasterCheckProcess$", "--", "-data", dir)
			command.Env = append(os.Environ(), "MASTERCHECK_TEST_CHILD=1")
			output, err := command.CombinedOutput()
			if expected == "" {
				if err != nil || !strings.Contains(string(output), "blocked mission rewards=0 (across 0 missions) granted-with-gap=0") {
					t.Fatalf("supported current-server rewards were blocked: %v\n%s", err, output)
				}
			} else {
				exit, ok := err.(*exec.ExitError)
				if !ok || exit.ExitCode() != 3 || !strings.Contains(string(output), expected) {
					t.Fatalf("invalid reward must still block with exit 3: %v\n%s", err, output)
				}
			}
		})
	}
}

func TestMasterCheckProcess(t *testing.T) {
	if os.Getenv("MASTERCHECK_TEST_CHILD") != "1" {
		return
	}
	for index, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"mastercheck"}, os.Args[index+1:]...)
			break
		}
	}
	flag.CommandLine = flag.NewFlagSet("mastercheck", flag.ExitOnError)
	main()
}
