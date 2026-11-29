package look

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// A sheet that closes takes the keyboard with it, as the Add sheet closing in code after it sent its link left it up over the page; one that was never open leaves the field being typed in as it is.
func TestASheetThatClosesDismissesTheKeyboard(t *testing.T) {
	var open *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		open = core.NewSignal(cx, false)
		return core.View{Children: []core.Node{
			core.Input{TestID: "field", Label: "Link"},
			Dialog{TestID: "sheet", Open: open.Get, OnClose: func() { open.Set(false) }, Title: func() string { return "Add" }},
		}}
	}, nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone}))
	app.Focus("id:field")
	if !app.Find("id:field").Focused {
		t.Fatal("the field did not take focus")
	}
	open.Set(true)
	app.WaitUntil(time.Second, func() bool { return app.Exists("id:sheet") })
	app.Focus("id:field")
	open.Set(false)
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:field").Focused })
}
