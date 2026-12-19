package live

import (
	"testing"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/menus"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"golang.org/x/text/language"
)

func TestServerAppAcceptsTheNameShownInTheLiveMenu(t *testing.T) {
	loc := i18n.NewLocalizer(i18n.NewBundle(language.English), "en")
	sa := &ServerApp{loc: loc, appMenu: menus.NewApplicationMenu("", liveAppName, nil, loc)}
	lsid := model.LiveSessionInfoData{
		ServerName:  "Simulador",
		ServerID:    "Simulador",
		SessionInfo: model.SessionInfo{ServerName: "F1Champs Demo", WebSocketRunning: true},
	}
	sa.update(lsid, sa.trackThumbnailData)

	for _, button := range []string{"🟢 F1Champs Demo", "F1Champs Demo", "🟢 Simulador"} {
		if ok, _ := sa.AcceptButton(button); !ok {
			t.Errorf("button %q was not accepted", button)
		}
	}
	if ok, _ := sa.AcceptButton("🟢 Otro servidor"); ok {
		t.Error("a button of another server was accepted")
	}
}
