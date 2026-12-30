package i18n

func init() {
	add(map[string]Msg{
		"重启 PKP？":     {Hant: "重新啟動 PKP？", En: "Restart PKP?", Ja: "PKP を再起動しますか？", Ko: "PKP를 다시 시작할까요?"},
		"仍要重启 PKP 吗？": {Hant: "仍要重新啟動 PKP 嗎？", En: "Restart PKP anyway?", Ja: "それでも PKP を再起動しますか？", Ko: "그래도 PKP를 다시 시작할까요?"},
		"无法重启 PKP。请手动重新打开应用。": {
			Hant: "無法重新啟動 PKP。請手動重新開啟應用程式。",
			En:   "PKP couldn’t restart. Please open it again manually.",
			Ja:   "PKP を再起動できませんでした。手動でもう一度開いてください。",
			Ko:   "PKP를 다시 시작할 수 없습니다. 앱을 직접 다시 열어 주세요.",
		},
	})
}
