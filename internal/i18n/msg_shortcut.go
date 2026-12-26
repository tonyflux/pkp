package i18n

func init() {
	add(map[string]Msg{
		"保存目录已移动或不可用，请重新选择": {
			Hant: "儲存目錄已移動或無法使用，請重新選擇",
			En:   "The destination folder moved or is unavailable. Choose it again.",
			Ja:   "保存先が移動されたか利用できません。選び直してください。",
			Ko:   "저장 폴더가 이동되었거나 사용할 수 없습니다. 다시 선택해 주세요.",
		},
		"此快捷方式已失效或不属于本机，请在 PKP 中重新创建": {
			Hant: "此捷徑已失效或不屬於本機，請在 PKP 中重新建立",
			En:   "This shortcut is invalid or was created on another device. Create it again in PKP.",
			Ja:   "このショートカットは無効か、別の端末で作成されました。PKP で作成し直してください。",
			Ko:   "유효하지 않거나 다른 기기에서 만든 바로가기입니다. PKP에서 다시 만들어 주세요.",
		},
		"无法验证云端资源，请检查网络及原账号中的文件或文件夹是否仍可用": {
			Hant: "無法驗證雲端資源，請檢查網路及原帳號中的檔案或資料夾是否仍可用",
			En:   "Could not verify the cloud item. Check your connection and whether the file or folder is still available in the original account.",
			Ja:   "クラウドの項目を確認できません。ネットワーク接続と、元のアカウントでファイルまたはフォルダがまだ利用可能かを確認してください。",
			Ko:   "클라우드 항목을 확인할 수 없습니다. 네트워크 연결과 원래 계정에서 파일 또는 폴더를 계속 사용할 수 있는지 확인해 주세요.",
		},
		"请重新登录创建快捷方式的账号": {
			Hant: "請重新登入建立捷徑的帳號",
			En:   "Sign in again to the account that created this shortcut.",
			Ja:   "ショートカットを作成したアカウントに再ログインしてください。",
			Ko:   "바로가기를 만든 계정으로 다시 로그인해 주세요.",
		},
		"无法创建快捷方式，请选择可写的本地文件夹并检查磁盘空间": {
			Hant: "無法建立捷徑，請選擇可寫入的本機資料夾並檢查磁碟空間",
			En:   "Could not create the shortcut. Choose a writable local folder and check available disk space.",
			Ja:   "ショートカットを作成できません。書き込み可能なローカルフォルダを選択し、ディスクの空き容量を確認してください。",
			Ko:   "바로가기를 만들 수 없습니다. 쓰기 가능한 로컬 폴더를 선택하고 디스크 여유 공간을 확인해 주세요.",
		},
	})
}
