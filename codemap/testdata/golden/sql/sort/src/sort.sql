SELECT id FROM users WHERE id > 1 ORDER BY created_at DESC;

SELECT DISTINCT country FROM users WHERE id > 1;

SELECT id FROM a WHERE id > 1 UNION SELECT id FROM b WHERE id > 1;

SELECT id FROM a WHERE id > 1 UNION ALL SELECT id FROM b WHERE id > 1;

SELECT id, row_number() OVER (PARTITION BY team ORDER BY score) FROM players WHERE id > 1;
