package i18n

func init() {
	add(map[string]Msg{
		"服务器模式不支持移除本机技能":               {Hant: "伺服器模式不支援移除本機技能", En: "Local skills cannot be removed in server mode", Ja: "サーバーモードではローカルスキルを削除できません", Ko: "서버 모드에서는 로컬 스킬을 제거할 수 없습니다"},
		"技能目录名称无效":                     {Hant: "技能目錄名稱無效", En: "Invalid skill directory name", Ja: "スキルのディレクトリ名が無効です", Ko: "스킬 디렉터리 이름이 올바르지 않습니다"},
		"技能目录已变化，请重新打开移除确认":            {Hant: "技能目錄已變更，請重新開啟移除確認", En: "The skill directory changed; open the removal confirmation again", Ja: "スキルのディレクトリが変更されました。削除確認を開き直してください", Ko: "스킬 디렉터리가 변경되었습니다. 제거 확인을 다시 여세요"},
		"无法打开技能目录":                     {Hant: "無法開啟技能目錄", En: "Cannot open the skills directory", Ja: "スキルディレクトリを開けません", Ko: "스킬 디렉터리를 열 수 없습니다"},
		"无法检查技能目录":                     {Hant: "無法檢查技能目錄", En: "Cannot inspect the skills directory", Ja: "スキルディレクトリを確認できません", Ko: "스킬 디렉터리를 확인할 수 없습니다"},
		"无法解析技能目录":                     {Hant: "無法解析技能目錄", En: "Cannot resolve the skills directory", Ja: "スキルディレクトリを解決できません", Ko: "스킬 디렉터리 경로를 확인할 수 없습니다"},
		"无法列出技能目录":                     {Hant: "無法列出技能目錄", En: "Cannot list the skills directory", Ja: "スキルディレクトリを一覧表示できません", Ko: "스킬 디렉터리 목록을 읽을 수 없습니다"},
		"技能目录不可用":                      {Hant: "技能目錄無法使用", En: "The skill directory is unavailable", Ja: "スキルディレクトリを利用できません", Ko: "스킬 디렉터리를 사용할 수 없습니다"},
		"无法确认技能目录身份":                   {Hant: "無法確認技能目錄身分", En: "Cannot verify the skill directory identity", Ja: "スキルディレクトリの識別情報を確認できません", Ko: "스킬 디렉터리의 식별 정보를 확인할 수 없습니다"},
		"移除确认已失效，请重新操作":                {Hant: "移除確認已失效，請重新操作", En: "The removal confirmation expired; try again", Ja: "削除確認の有効期限が切れました。もう一度操作してください", Ko: "제거 확인이 만료되었습니다. 다시 시도하세요"},
		"移入系统回收站未完成：%w":                {Hant: "移至系統回收站未完成：%w", En: "Moving to the system trash did not complete: %w", Ja: "システムのごみ箱への移動は完了しませんでした：%w", Ko: "시스템 휴지통으로 이동을 완료하지 못했습니다: %w"},
		"技能已移入系统回收站，但设置未能保存：%w":        {Hant: "技能已移至系統回收站，但設定未能儲存：%w", En: "The skill was moved to the system trash, but settings could not be saved: %w", Ja: "スキルをごみ箱に移動しましたが、設定を保存できませんでした：%w", Ko: "스킬을 시스템 휴지통으로 옮겼지만 설정을 저장하지 못했습니다: %w"},
		"移回失败，项目可能位于 %s（根目录也可能已移动）：%w": {Hant: "移回失敗，項目可能位於 %s（根目錄也可能已移動）：%w", En: "Could not restore the item; it may be at %s (the root may also have moved): %w", Ja: "元の場所に戻せませんでした。項目は %s にある可能性があります（ルートディレクトリも移動した可能性があります）：%w", Ko: "항목을 되돌리지 못했습니다. 항목이 %s에 있을 수 있으며 루트 디렉터리도 이동되었을 수 있습니다: %w"},
		"系统回收站操作失败，项目可能已经移入回收站：%w":     {Hant: "系統回收站操作失敗，項目可能已移入回收站：%w", En: "The system trash operation failed; the item may already be in the trash: %w", Ja: "システムのごみ箱への操作に失敗しました。項目は既にごみ箱にある可能性があります：%w", Ko: "시스템 휴지통 작업에 실패했습니다. 항목이 이미 휴지통에 있을 수 있습니다: %w"},
		"操作未完成，项目可能位于 %s 或系统回收站：%w":    {Hant: "作業未完成，項目可能位於 %s 或系統回收站：%w", En: "The operation did not complete; the item may be at %s or in the system trash: %w", Ja: "操作は完了しませんでした。項目は %s またはシステムのごみ箱にある可能性があります：%w", Ko: "작업이 완료되지 않았습니다. 항목이 %s 또는 시스템 휴지통에 있을 수 있습니다: %w"},
		"技能已移入系统回收站，但列表未能刷新：%w":        {Hant: "技能已移至系統回收站，但清單未能重新整理：%w", En: "The skill was moved to the system trash, but the list could not be refreshed: %w", Ja: "スキルをごみ箱に移動しましたが、一覧を更新できませんでした：%w", Ko: "스킬을 시스템 휴지통으로 옮겼지만 목록을 새로 고치지 못했습니다: %w"},
	})
}
