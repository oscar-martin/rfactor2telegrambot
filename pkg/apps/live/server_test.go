package live

import (
	"strings"
	"testing"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/menus"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/model"
	"github.com/oscar-martin/rfactor2telegrambot/pkg/servers"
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

func TestServersWithTheSameNameGetTheirOwnButton(t *testing.T) {
	loc := i18n.NewLocalizer(i18n.NewBundle(language.English), "en")
	newApp := func(id string) *ServerApp {
		sa := &ServerApp{loc: loc, serverID: id, appMenu: menus.NewApplicationMenu("", liveAppName, nil, loc)}
		sa.update(model.LiveSessionInfoData{ServerName: id, ServerID: id,
			SessionInfo: model.SessionInfo{ServerName: "F1Champs", WebSocketRunning: true}}, sa.trackThumbnailData)
		return sa
	}
	a, b := newApp("Server1"), newApp("Server2")

	la := &LiveApp{servers: []servers.Server{
		{ID: "Server1", Name: "F1Champs"}, {ID: "Server2", Name: "F1Champs"}, {ID: "Server3", Name: "Otro"},
	}}
	labels := []string{la.buttonLabel(0), la.buttonLabel(1), la.buttonLabel(2)}
	if labels[0] == labels[1] {
		t.Fatalf("two servers share the button %q", labels[0])
	}
	if strings.Contains(labels[2], "(") {
		t.Errorf("a server with a unique name got a suffix: %q", labels[2])
	}
	if ok, _ := a.AcceptButton(labels[1]); ok {
		t.Errorf("server 1 accepted the button of server 2: %q", labels[1])
	}
	if ok, _ := b.AcceptButton(labels[1]); !ok {
		t.Errorf("server 2 did not accept its button %q", labels[1])
	}
	if ok, _ := a.AcceptButton(labels[0]); !ok {
		t.Errorf("server 1 did not accept its button %q", labels[0])
	}
}
