package i18n

func init() {
	add(map[string]Msg{
		"无法保存许可证校验结果，请检查本机存储后重试":      {Hant: "無法儲存授權驗證結果，請檢查本機儲存空間後重試", En: "Could not save the license verification result. Check local storage and try again.", Ja: "ライセンスの検証結果を保存できません。端末のストレージを確認してから再試行してください。", Ko: "라이선스 확인 결과를 저장할 수 없습니다. 기기 저장 공간을 확인하고 다시 시도하세요."},
		"请选择许可证所属账号":                  {Hant: "請選擇授權所屬帳號", En: "Choose an account for the license", Ja: "ライセンスを使用するアカウントを選択してください", Ko: "라이선스를 사용할 계정을 선택하세요"},
		"请输入有效的激活码":                   {Hant: "請輸入有效的啟用碼", En: "Enter a valid activation code", Ja: "有効なアクティベーションコードを入力してください", Ko: "유효한 활성화 코드를 입력하세요"},
		"账号身份发生变化，请重新登录后再试":           {Hant: "帳號身分發生變化，請重新登入後再試", En: "The account identity changed; sign in again and retry", Ja: "アカウントの識別情報が変わりました。再ログインしてお試しください", Ko: "계정 식별 정보가 변경되었습니다. 다시 로그인한 후 시도하세요"},
		"当前构建未配置许可证校验服务或公钥":           {Hant: "目前建置未設定授權驗證服務或公鑰", En: "This build is missing a license service or public key", Ja: "このビルドにはライセンス検証サービスまたは公開鍵が設定されていません", Ko: "이 빌드에는 라이선스 검증 서비스 또는 공개 키가 설정되어 있지 않습니다"},
		"云端或本地 PKP 许可证无效，签名校验未通过":     {Hant: "雲端或本機 PKP 授權無效，簽章驗證未通過", En: "The cloud or local PKP license is invalid and failed signature verification", Ja: "クラウドまたはローカルの PKP ライセンスが無効で、署名検証に失敗しました", Ko: "클라우드 또는 로컬 PKP 라이선스가 유효하지 않아 서명 검증에 실패했습니다"},
		"PKP 许可证绑定的 PikPak 账号与当前账号不符": {Hant: "PKP 授權綁定的 PikPak 帳號與目前帳號不符", En: "The PKP license is bound to a different PikPak account", Ja: "PKP ライセンスに紐づく PikPak アカウントが現在のアカウントと一致しません", Ko: "PKP 라이선스에 연결된 PikPak 계정이 현재 계정과 일치하지 않습니다"},
		"PKP 许可证已过期":                  {Hant: "PKP 授權已過期", En: "The PKP license has expired", Ja: "PKP ライセンスの有効期限が切れています", Ko: "PKP 라이선스가 만료되었습니다"},
		"PKP 许可证已被吊销":                 {Hant: "PKP 授權已被撤銷", En: "The PKP license has been revoked", Ja: "PKP ライセンスは失効しています", Ko: "PKP 라이선스가 해지되었습니다"},
		"已达到该许可证的最大激活设备数上限":           {Hant: "已達到此授權的最大啟用裝置數上限", En: "The maximum number of activated devices for this license has been reached", Ja: "このライセンスの最大アクティベート端末数に達しました", Ko: "이 라이선스의 최대 활성화 기기 수에 도달했습니다"},
		"激活码无效":        {Hant: "啟用碼無效", En: "The activation code is invalid", Ja: "アクティベーションコードが無効です", Ko: "활성화 코드가 유효하지 않습니다"},
		"激活码已被使用":      {Hant: "啟用碼已被使用", En: "The activation code has already been used", Ja: "アクティベーションコードはすでに使用されています", Ko: "활성화 코드가 이미 사용되었습니다"},
		"激活码已过期":       {Hant: "啟用碼已過期", En: "The activation code has expired", Ja: "アクティベーションコードの有効期限が切れています", Ko: "활성화 코드가 만료되었습니다"},
		"请求过于频繁，请稍后再试": {Hant: "請求過於頻繁，請稍後再試", En: "Too many requests; try again later", Ja: "リクエストが多すぎます。しばらくしてからもう一度お試しください", Ko: "요청이 너무 많습니다. 잠시 후 다시 시도하세요"},
		"云端 PKP 许可证文件存在冲突，请先在 PikPak 中核对": {Hant: "雲端 PKP 授權檔案存在衝突，請先在 PikPak 中核對", En: "The cloud PKP license file conflicts; check it in PikPak first", Ja: "クラウドの PKP ライセンスファイルが競合しています。先に PikPak で確認してください", Ko: "클라우드 PKP 라이선스 파일이 충돌합니다. 먼저 PikPak에서 확인하세요"},
		"云端 PKP 许可证尚未确认完成，请稍后重新检查":        {Hant: "雲端 PKP 授權尚未確認完成，請稍後重新檢查", En: "The cloud PKP license is not confirmed complete; check again later", Ja: "クラウドの PKP ライセンス完了を確認できませんでした。後ほど再確認してください", Ko: "클라우드 PKP 라이선스 완료가 확인되지 않았습니다. 나중에 다시 확인하세요"},
	})
}
