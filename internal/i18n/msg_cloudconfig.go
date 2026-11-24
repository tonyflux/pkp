package i18n

func init() {
	add(map[string]Msg{
		"请选择云端配置所属账号":                      {Hant: "請選擇雲端設定所屬帳號", En: "Choose an account for cloud configuration", Ja: "クラウド設定を使用するアカウントを選択してください", Ko: "클라우드 설정을 사용할 계정을 선택하세요"},
		"账号身份发生变化，请重新登录后再试":                {Hant: "帳號身分發生變化，請重新登入後再試", En: "The account identity changed; sign in again and retry", Ja: "アカウントの識別情報が変わりました。再ログインしてお試しください", Ko: "계정 식별 정보가 변경되었습니다. 다시 로그인한 후 시도하세요"},
		"云端 PKP 配置存在冲突，请先在 PikPak 中核对":     {Hant: "雲端 PKP 設定存在衝突，請先在 PikPak 中核對", En: "The PKP cloud configuration conflicts; check it in PikPak first", Ja: "PKP のクラウド設定が競合しています。先に PikPak で確認してください", Ko: "PKP 클라우드 설정이 충돌합니다. 먼저 PikPak에서 확인하세요"},
		"云端 PKP 配置无效或版本不受支持，原文件未修改":        {Hant: "雲端 PKP 設定無效或版本不受支援，原檔案未修改", En: "The PKP cloud configuration is invalid or its version is unsupported; the original file was not changed", Ja: "PKP のクラウド設定が無効か、未対応のバージョンです。元のファイルは変更していません", Ko: "PKP 클라우드 설정이 잘못되었거나 지원하지 않는 버전입니다. 원본 파일은 변경하지 않았습니다"},
		"云端 PKP 配置不属于此 PikPak 账号，原文件未修改":   {Hant: "雲端 PKP 設定不屬於此 PikPak 帳號，原檔案未修改", En: "The PKP cloud configuration belongs to a different PikPak account; the original file was not changed", Ja: "PKP のクラウド設定は別の PikPak アカウントのものです。元のファイルは変更していません", Ko: "PKP 클라우드 설정이 다른 PikPak 계정에 속합니다. 원본 파일은 변경하지 않았습니다"},
		"云端 PKP 配置尚未确认完成，请稍后重新查看；可能保留临时文件": {Hant: "雲端 PKP 設定尚未確認完成，請稍後重新查看；可能保留暫存檔案", En: "The PKP cloud configuration is not confirmed complete; check again later. Temporary files may remain", Ja: "PKP のクラウド設定の完了を確認できません。後ほど再確認してください。一時ファイルが残っている可能性があります", Ko: "PKP 클라우드 설정 완료가 확인되지 않았습니다. 나중에 다시 확인하세요. 임시 파일이 남아 있을 수 있습니다"},
	})
}
