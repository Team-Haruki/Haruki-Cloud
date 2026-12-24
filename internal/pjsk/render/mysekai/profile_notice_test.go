package mysekai

import (
	"testing"

	"haruki-cloud/internal/pjsk/drawing"
	renderregion "haruki-cloud/internal/pjsk/region"
)

func TestMySekaiProfileCardKeepsNotice(t *testing.T) {
	notice := "notice"
	card := (&Controller{}).mysekaiProfileCard(renderregion.JP, map[string]any{}, &drawing.ProfileCardRequest{
		Profile:      &drawing.BasicProfile{Nickname: "Suite User"},
		ErrorMessage: &notice,
	}, false)
	if card == nil || card.ErrorMessage == nil || *card.ErrorMessage != notice {
		t.Fatalf("card = %+v, want the notice kept", card)
	}
}
