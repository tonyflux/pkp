package i18n

func init() {
	add(map[string]Msg{
		"PKP 授权结果":                          {Hant: "PKP 授權結果", En: "PKP Authorization", Ja: "PKP 認証結果", Ko: "PKP 인증 결과"},
		"已完成浏览器授权":                          {Hant: "已完成瀏覽器授權", En: "Browser authorization received", Ja: "ブラウザーでの認証を受け取りました", Ko: "브라우저 인증을 완료했습니다"},
		"请返回 PKP 完成连接并查看结果，现在可以关闭此标签页。":       {Hant: "請返回 PKP 完成連線並查看結果，現在可以關閉此分頁。", En: "Return to PKP to finish connecting and see the result. You may close this tab.", Ja: "PKP に戻って接続を完了し、結果を確認してください。このタブは閉じてかまいません。", Ko: "PKP로 돌아가 연결을 완료하고 결과를 확인하세요. 이제 이 탭을 닫아도 됩니다."},
		"授权未完成":                             {Hant: "授權未完成", En: "Authorization not completed", Ja: "認証が完了しませんでした", Ko: "인증이 완료되지 않았습니다"},
		"授权被拒绝或回调参数无效。请返回 PKP 查看详情或重试，现在可以关闭此标签页。": {Hant: "授權遭拒或回呼參數無效。請返回 PKP 查看詳情或重試，現在可以關閉此分頁。", En: "Authorization was denied or the callback was invalid. Return to PKP for details or to try again. You may close this tab.", Ja: "認可が拒否されたか、コールバックのパラメーターが無効でした。PKP に戻って詳細を確認するか再試行してください。このタブは閉じてかまいません。", Ko: "인증이 거부되었거나 콜백 매개변수가 올바르지 않습니다. PKP로 돌아가 세부 정보를 확인하거나 다시 시도하세요. 이제 이 탭을 닫아도 됩니다."},
		"授权回调无效":                            {Hant: "授權回呼無效", En: "Invalid authorization callback", Ja: "無効な認証コールバック", Ko: "올바르지 않은 인증 콜백"},
		"此授权链接已失效或参数无效。请返回 PKP 重新发起授权，现在可以关闭此标签页。": {Hant: "此授權連結已失效或參數無效。請返回 PKP 重新發起授權，現在可以關閉此分頁。", En: "This authorization link is invalid or has expired. Return to PKP to start authorization again. You may close this tab.", Ja: "この認証リンクは無効または期限切れです。PKP に戻って認証をやり直してください。このタブは閉じてかまいません。", Ko: "이 인증 링크가 만료되었거나 올바르지 않습니다. PKP로 돌아가 인증을 다시 시작하세요. 이제 이 탭을 닫아도 됩니다."},
		"可安全关闭此标签页":                         {Hant: "可安全關閉此分頁", En: "Safe to close this tab", Ja: "このタブを安全に閉じられます", Ko: "이 탭을 안전하게 닫을 수 있습니다"},
	})
}
