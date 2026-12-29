package i18n

func init() {
	add(map[string]Msg{
		"本次运行已停用 PKP 自动登录，但未能保存。重启后可能恢复，请检查本机存储权限后重试。": {Hant: "本次執行已停用 PKP 自動登入，但無法儲存。重新啟動後可能恢復，請檢查本機儲存權限後重試。", En: "PKP automatic sign-in is off for now, but the change could not be saved. It may resume after restart. Check local storage permissions and retry.", Ja: "今回は PKP の自動ログインを停止しましたが、設定を保存できませんでした。再起動後に再開する可能性があります。端末の書き込み権限を確認して再試行してください。", Ko: "이번 실행에서는 PKP 자동 로그인을 껐지만 설정을 저장하지 못했습니다. 재시작하면 자동 로그인이 다시 켜질 수 있습니다. 저장 권한을 확인한 후 다시 시도하세요."},
		"无法连接 PKP 登录服务，请稍后再试":                                {Hant: "無法連線至 PKP 登入服務，請稍後再試", En: "Couldn’t reach the PKP sign-in service. Try again later.", Ja: "PKP ログインサービスに接続できません。しばらくしてからもう一度お試しください。", Ko: "PKP 로그인 서비스에 연결할 수 없습니다. 잠시 후 다시 시도하세요."},
		"PKP 登录已失效，请重新连接":                                    {Hant: "PKP 登入已失效，請重新連線", En: "Your PKP session has expired. Reconnect to PKP.", Ja: "PKP セッションの有効期限が切れました。再接続してください。", Ko: "PKP 세션이 만료되었습니다. 다시 연결하세요."},
		"另一台设备刚更新了备份，请核对后再试":                                 {Hant: "另一部裝置剛更新了備份，請確認後再試", En: "Another device updated this backup. Check it before trying again.", Ja: "別の端末でバックアップが更新されました。内容を確認してからもう一度お試しください。", Ko: "다른 기기에서 백업을 업데이트했습니다. 확인 후 다시 시도하세요."},
		"请先在账号管理中登录 PKP":                                     {Hant: "請先在帳號管理中登入 PKP", En: "Sign in to PKP in Accounts first.", Ja: "まずアカウント管理で PKP にログインしてください。", Ko: "계정 관리에서 먼저 PKP에 로그인하세요."},
		"无法保存 PKP 登录选择，请检查本机存储权限":                            {Hant: "無法儲存 PKP 登入選擇，請檢查本機儲存權限", En: "Couldn’t save your PKP sign-in choice. Check local storage permissions.", Ja: "PKP ログインの設定を保存できません。端末の書き込み権限を確認してください。", Ko: "PKP 로그인 설정을 저장할 수 없습니다. 기기의 저장 권한을 확인하세요."},
		"无法确认云盘中的 PKP 数据，请检查 /.pkp 后重试":                      {Hant: "無法確認雲端硬碟中的 PKP 資料，請檢查 /.pkp 後重試", En: "Couldn’t verify the PKP files on your drive. Check /.pkp and try again.", Ja: "クラウド上の PKP データを確認できません。/.pkp を確認して、もう一度お試しください。", Ko: "클라우드의 PKP 데이터를 확인할 수 없습니다. /.pkp를 확인한 후 다시 시도하세요."},
		"PKP 登录凭据缺失或不匹配，请检查 /.pkp/login.json。要重新设置，请先退出 PKP": {Hant: "PKP 登入憑證遺失或不符，請檢查 /.pkp/login.json。若要重新設定，請先登出 PKP", En: "PKP credentials are missing or don’t match. Check /.pkp/login.json. To set up again, sign out of PKP first.", Ja: "PKP ログイン情報がないか、一致しません。/.pkp/login.json を確認してください。再設定するには先に PKP からログアウトしてください。", Ko: "PKP 로그인 정보가 없거나 일치하지 않습니다. /.pkp/login.json을 확인하세요. 재설정하려면 먼저 PKP에서 로그아웃하세요."},
		"没有可用的界面偏好备份，请先备份或检查 /.pkp":                          {Hant: "沒有可用的介面偏好備份，請先備份或檢查 /.pkp", En: "No usable appearance backup. Create a backup or check /.pkp.", Ja: "利用できる表示設定のバックアップがありません。バックアップを作成するか、/.pkp を確認してください。", Ko: "사용할 수 있는 화면 설정 백업이 없습니다. 먼저 백업하거나 /.pkp를 확인하세요."},
	})
}
