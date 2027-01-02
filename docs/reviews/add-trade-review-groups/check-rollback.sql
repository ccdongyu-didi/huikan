-- MySQL 8.4, one workspace at a time, read only. See acceptance.md.
WITH original_refs AS (
    SELECT IF(t.ibkr_close_id='', 0, 1) AS is_closing,
           IF(t.ibkr_close_id='', t.id, t.ibkr_close_id) AS ref_id,
           t.trade_date, COALESCE(a.account,'') AS account
    FROM trades t
    LEFT JOIN ibkr_close_accounts a ON t.ibkr_close_id<>'' AND a.close_id=t.ibkr_close_id
), live_refs AS (
    SELECT is_closing, ref_id, MIN(trade_date) AS first_day, MAX(trade_date) AS last_day,
           MIN(account) AS account
    FROM original_refs GROUP BY is_closing, ref_id
), marked AS (
    SELECT is_closing, ref_id FROM trade_ratings
    UNION SELECT is_closing, ref_id FROM trade_tags
    UNION SELECT 1, ref_id FROM closing_notes
)
SELECT
    (SELECT COUNT(*) FROM review_group_members m
     LEFT JOIN live_refs r USING (is_closing,ref_id)
     WHERE r.ref_id IS NULL OR r.first_day<>m.trade_date OR r.last_day<>m.trade_date
        OR m.account<>r.account OR (m.is_closing=1 AND r.account='')) AS invalid_members,
    (SELECT COUNT(*) FROM marked v LEFT JOIN live_refs r USING (is_closing,ref_id)
     WHERE r.ref_id IS NULL) AS orphan_reviews,
    (SELECT COUNT(*) FROM review_group_pending p
     LEFT JOIN live_refs r ON p.candidate_ref=CONCAT(IF(r.is_closing=1,'close:','trade:'),r.ref_id)
     WHERE p.phase IN ('pending','detached') AND p.candidate_ref<>''
       AND (r.ref_id IS NULL OR r.first_day<>p.target_date OR r.last_day<>p.target_date)) AS invalid_candidates,
    (SELECT COUNT(*) FROM ibkr_trade_executions e LEFT JOIN ibkr_trade_execution_refs i
     USING (config_key,account,trade_id)
     WHERE i.trade_id IS NULL OR i.close_key<>SHA2(CONCAT(e.account,CHAR(0),e.trade_id),256))
    + (SELECT COUNT(*) FROM ibkr_trade_execution_refs i LEFT JOIN ibkr_trade_executions e
       USING (config_key,account,trade_id) WHERE e.trade_id IS NULL) AS invalid_index,
    (SELECT COUNT(*) FROM review_group_state WHERE scope_key='lock' AND detail<>'') AS lock_rows,
    (SELECT COUNT(*) FROM review_group_state WHERE scope_key='archive' AND revision=1) AS ready_rows;
