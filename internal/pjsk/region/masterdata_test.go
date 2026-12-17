package region

import "testing"

func TestMasterdataRepoDir(t *testing.T) {
	for region, want := range map[Value]string{
		JP:        "haruki-sekai-master",
		CN:        "haruki-sekai-sc-master",
		TW:        "haruki-sekai-tc-master",
		KR:        "haruki-sekai-kr-master",
		EN:        "haruki-sekai-en-master",
		" Cn ":    "haruki-sekai-sc-master",
		"xx":      "",
		Unknown:   "",
		"jp/../x": "",
	} {
		if got := MasterdataRepoDir(region); got != want {
			t.Errorf("MasterdataRepoDir(%q) = %q, want %q", region, got, want)
		}
	}
}

func TestForMasterdataRepoDirRoundTrips(t *testing.T) {
	for _, region := range GameRegions() {
		got, ok := ForMasterdataRepoDir(" " + MasterdataRepoDir(region) + " ")
		if !ok || got != region {
			t.Errorf("ForMasterdataRepoDir(%s) = %q, %v", region, got, ok)
		}
	}
	if got, ok := ForMasterdataRepoDir("HARUKI-SEKAI-EN-MASTER"); !ok || got != EN {
		t.Errorf("case-insensitive lookup = %q, %v", got, ok)
	}
	if _, ok := ForMasterdataRepoDir("master"); ok {
		t.Error("unknown repository resolved to a region")
	}
}

func TestGameRegionsIsACopyOfEveryGameRegion(t *testing.T) {
	regions := GameRegions()
	if len(regions) != 5 {
		t.Fatalf("GameRegions() = %v", regions)
	}
	for _, region := range regions {
		if !region.IsGame() {
			t.Errorf("%s is not a game region", region)
		}
		if _, err := Parse(region.String()); err != nil {
			t.Errorf("Parse(%s) = %v", region, err)
		}
	}
	regions[0] = "xx"
	if GameRegions()[0] == "xx" {
		t.Fatal("GameRegions returned the shared array")
	}
	if Value("xx").IsGame() || Unknown.IsGame() {
		t.Fatal("non-game value reported as a game region")
	}
}
