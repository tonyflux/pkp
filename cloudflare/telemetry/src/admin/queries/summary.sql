-- ?1 first day of the range, ?2 today, ?3 yesterday, ?4 six days back, ?5 29 days back.
SELECT
	(SELECT count(*) FROM daily WHERE day = ?2) AS today,
	(SELECT count(*) FROM daily WHERE day = ?3) AS yesterday,
	(SELECT count(DISTINCT CASE WHEN user_day != '' THEN user_day ELSE 'i:' || install_id END) FROM daily WHERE day = ?2) AS todayUsers,
	(SELECT count(DISTINCT CASE WHEN user_day != '' THEN user_day ELSE 'i:' || install_id END) FROM daily WHERE day = ?3) AS yesterdayUsers,
	(SELECT count(DISTINCT CASE WHEN um != '' THEN um ELSE 'i:' || install_id END)
	 FROM (SELECT install_id, max(user_month) AS um FROM daily WHERE substr(day, 1, 7) = substr(?2, 1, 7) AND day <= ?2 GROUP BY install_id)) AS monthUsers,
	(SELECT count(DISTINCT install_id) FROM daily WHERE day BETWEEN ?4 AND ?2) AS active7,
	(SELECT count(DISTINCT install_id) FROM daily WHERE day BETWEEN ?5 AND ?2) AS active30,
	(SELECT count(DISTINCT install_id) FROM daily WHERE day BETWEEN ?1 AND ?2) AS active,
	(SELECT count(DISTINCT install_id) FROM daily WHERE day <= ?2) AS observed;
