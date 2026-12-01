package main

// The Kando account's actions on Settings › 会员 (settings.App), from state_kandoaccount.go. The page calls them from its handlers, which tell the revision, so none of them calls Changed itself.

func (a *app) KandoSignIn()       { a.kandoSignIn() }
func (a *app) KandoCancelSignIn() { a.kandoCancelSignIn() }
func (a *app) KandoSignOut()      { a.kandoSignOut() }
