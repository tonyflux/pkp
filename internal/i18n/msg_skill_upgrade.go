package i18n

func init() {
	add(map[string]Msg{
		"服务器模式不支持检查本机技能更新":                 {Hant: "伺服器模式不支援檢查本機技能更新", En: "Local skill update checks are unavailable in server mode", Ja: "サーバーモードではローカルスキルの更新を確認できません", Ko: "서버 모드에서는 로컬 스킬 업데이트를 확인할 수 없습니다"},
		"服务器模式不支持升级本机技能":                   {Hant: "伺服器模式不支援升級本機技能", En: "Local skills cannot be upgraded in server mode", Ja: "サーバーモードではローカルスキルを更新できません", Ko: "서버 모드에서는 로컬 스킬을 업데이트할 수 없습니다"},
		"技能目录已变化，请刷新后重试":                   {Hant: "技能目錄已變更，請重新整理後重試", En: "The skills directory changed; refresh and try again", Ja: "スキルディレクトリが変更されました。更新してから再試行してください", Ko: "스킬 디렉터리가 변경되었습니다. 새로 고침 후 다시 시도하세요"},
		"该技能缺少安装来源记录，无法检查更新":               {Hant: "此技能缺少安裝來源紀錄，無法檢查更新", En: "This skill has no recorded install source and cannot be checked for updates", Ja: "このスキルにはインストール元の記録がないため、更新を確認できません", Ko: "이 스킬은 설치 출처 기록이 없어 업데이트를 확인할 수 없습니다"},
		"技能来源格式无效，无法检查更新":                  {Hant: "技能來源格式無效，無法檢查更新", En: "The skill source format is invalid and cannot be checked for updates", Ja: "スキルの提供元形式が無効なため、更新を確認できません", Ko: "스킬 출처 형식이 잘못되어 업데이트를 확인할 수 없습니다"},
		"符号链接技能不支持直接升级，请手动更新目标目录":          {Hant: "符號連結技能不支援直接升級，請手動更新目標目錄", En: "Symlinked skills cannot be upgraded directly; update the target directory manually", Ja: "シンボリックリンクのスキルは直接更新できません。リンク先を手動で更新してください", Ko: "심볼릭 링크 스킬은 직접 업데이트할 수 없습니다. 대상 디렉터리를 수동으로 업데이트하세요"},
		"升级预览已失效，请重新检查更新":                  {Hant: "升級預覽已失效，請重新檢查更新", En: "The upgrade preview expired or is invalid; check for updates again", Ja: "更新プレビューの有効期限が切れました。もう一度更新を確認してください", Ko: "업데이트 미리 보기가 만료되었습니다. 업데이트를 다시 확인하세요"},
		"技能目录已变化，请重新检查更新":                  {Hant: "技能目錄已變更，請重新檢查更新", En: "The skill directory changed; check for updates again", Ja: "スキルディレクトリが変更されました。もう一度更新を確認してください", Ko: "스킬 디렉터리가 변경되었습니다. 업데이트를 다시 확인하세요"},
		"技能安装记录已变化，请重新检查更新":                {Hant: "技能安裝紀錄已變更，請重新檢查更新", En: "The skill install record changed; check for updates again", Ja: "スキルのインストール記録が変更されました。もう一度更新を確認してください", Ko: "스킬 설치 기록이 변경되었습니다. 업데이트를 다시 확인하세요"},
		"无法备份现有技能目录：%w":                    {Hant: "無法備份現有技能目錄：%w", En: "Could not back up the existing skill directory: %w", Ja: "既存のスキルディレクトリをバックアップできませんでした：%w", Ko: "기존 스킬 디렉터리를 백업할 수 없습니다: %w"},
		"升级未完成，已保留原技能：%w":                  {Hant: "升級未完成，已保留原技能：%w", En: "Upgrade did not complete; the existing skill was preserved: %w", Ja: "更新は完了せず、元のスキルを保持しました：%w", Ko: "업데이트가 완료되지 않아 기존 스킬을 유지했습니다: %w"},
		"升级未完成且未能恢复原技能（旧版本保留于 %s）：%w":      {Hant: "升級未完成且未能還原原技能（舊版本保留於 %s）：%w", En: "Upgrade failed and could not restore the original skill (previous version kept at %s): %w", Ja: "更新に失敗し、元のスキルを復元できませんでした（旧バージョンは %s に保持されています）：%w", Ko: "업데이트에 실패하여 기존 스킬을 복원하지 못했습니다(이전 버전 위치: %s): %w"},
		"技能已升级，但旧版本未能移入系统回收站（已保留于 %s）：%w": {Hant: "技能已升級，但舊版本未能移至系統回收站（已保留於 %s）：%w", En: "Skill upgraded, but the previous version could not move to system Trash (kept at %s): %w", Ja: "スキルは更新されましたが、旧バージョンをごみ箱に移動できませんでした（%s に保持されています）：%w", Ko: "스킬이 업데이트되었지만 이전 버전을 시스템 휴지통으로 옮기지 못했습니다(보관 위치: %s): %w"},
		"技能已升级，但安装记录未能保存：%w":               {Hant: "技能已升級，但安裝紀錄未能儲存：%w", En: "Skill upgraded, but install provenance could not be saved: %w", Ja: "スキルは更新されましたが、インストール記録を保存できませんでした：%w", Ko: "스킬이 업데이트되었지만 설치 기록을 저장하지 못했습니다: %w"},
		"技能已升级，但列表未能刷新：%w":                 {Hant: "技能已升級，但清單未能重新整理：%w", En: "Skill upgraded, but the list could not be refreshed: %w", Ja: "スキルは更新されましたが、一覧を更新できませんでした：%w", Ko: "스킬이 업데이트되었지만 목록을 새로 고치지 못했습니다: %w"},
	})
}
