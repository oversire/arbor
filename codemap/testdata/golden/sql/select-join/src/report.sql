SELECT o.id, u.email, p.name
FROM orders o
JOIN users u ON u.id = o.user_id
LEFT JOIN products p ON p.id = o.product_id
WHERE o.total > 100;
