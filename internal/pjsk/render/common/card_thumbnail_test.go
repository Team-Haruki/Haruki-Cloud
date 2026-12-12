package common

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	renderregion "haruki-cloud/internal/pjsk/region"
	"haruki-cloud/internal/pjsk/render/assets"
	"haruki-cloud/internal/pjsk/render/masterdata"
)

func TestResolveCardThumbnailPathDoesNotFallBackToMemberAsset(t *testing.T) {
	root := t.TempDir()
	helper := assets.NewAssetHelper(root, nil)
	target := filepath.Join(root, "asset", "cn-assets", "startapp", "character", "member", "card_test_rip", "card_after_training.png")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(target, []byte("png"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	got := ResolveCardThumbnailPath(helper, renderregion.CN, "card_test", true)
	want := filepath.ToSlash(filepath.Join("asset", "cn-assets", "startapp", "thumbnail", "chara", "card_test_after_training.png"))
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestBuildCardThumbnailUsesThumbnailPathWhenMemberAssetExists(t *testing.T) {
	root := t.TempDir()
	helper := assets.NewAssetHelper(root, nil)
	target := filepath.Join(root, "asset", "cn-assets", "startapp", "character", "member", "card_test_rip", "card_after_training.png")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(target, []byte("png"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	card := &masterdata.Card{
		ID:              1001,
		CardRarityType:  "rarity_4",
		Attr:            "cool",
		AssetBundleName: "card_test",
	}

	got := BuildCardThumbnail(helper, card, renderregion.CN, ThumbnailOptions{
		AfterTraining: true,
		TrainedArt:    true,
	})

	want := filepath.ToSlash(filepath.Join("asset", "cn-assets", "startapp", "thumbnail", "chara", "card_test_after_training.png"))
	if got.CardThumbnailPath != want {
		t.Fatalf("expected %q, got %q", want, got.CardThumbnailPath)
	}
}

func TestResolveCardThumbnailPathSupportsOnDemandThumbnailAsset(t *testing.T) {
	root := t.TempDir()
	helper := assets.NewAssetHelper(root, nil)
	target := filepath.Join(root, "asset", "en-assets", "ondemand", "thumbnail", "chara", "card_test_after_training.png")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(target, []byte("png"), 0o644); err != nil {
		t.Fatalf("write asset: %v", err)
	}

	got := ResolveCardThumbnailPath(helper, renderregion.EN, "card_test", true)
	want := filepath.ToSlash(filepath.Join("asset", "en-assets", "ondemand", "thumbnail", "chara", "card_test_after_training.png"))
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestBuildOwnedCardThumbnailShowsTheArtTheOwnerChose(t *testing.T) {
	helper := assets.NewAssetHelper(t.TempDir(), nil)
	level := 40

	// Only 3- and 4-star cards have after-training art; a lower card asking for it keeps its art.
	low := BuildOwnedCardThumbnail(helper, &masterdata.Card{ID: 1, AssetBundleName: "res001_no002", CardRarityType: "rarity_2", Attr: "cute"}, renderregion.JP,
		OwnedCard{Level: &level, DefaultImage: "special_training"})
	if !strings.HasSuffix(low.CardThumbnailPath, "res001_no002_normal.png") || low.IsAfterTraining == nil || *low.IsAfterTraining {
		t.Fatalf("unexpected 2-star thumbnail: %+v", low)
	}
	if !low.IsPcard || low.Level == nil || *low.Level != 40 || low.TrainRank == nil || *low.TrainRank != 0 || low.TrainRankImgPath != nil {
		t.Fatalf("unexpected 2-star level and rank: %+v", low)
	}

	birthday := BuildOwnedCardThumbnail(helper, &masterdata.Card{ID: 2, AssetBundleName: "res001_no099", CardRarityType: "rarity_birthday", Attr: "pure"}, renderregion.JP,
		OwnedCard{Level: &level, MasterRank: 2, SpecialTrainingStatus: "done"})
	if !strings.HasSuffix(birthday.RareImgPath, "card/rare_birthday.png") || birthday.BirthdayIconPath == nil {
		t.Fatalf("unexpected birthday thumbnail: %+v", birthday)
	}
	if birthday.TrainRankImgPath == nil || !strings.HasSuffix(*birthday.TrainRankImgPath, "card/train_rank_2.png") {
		t.Fatalf("unexpected birthday master rank: %+v", birthday)
	}
}
