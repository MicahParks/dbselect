-- dbselect: 1
-- name: Monthly revenue
-- engine: postgresql
-- kind: billing

-- Refunds are negative, so they subtract.
SELECT date_trunc('month', paid_at) AS month,
       sum(amount) AS revenue
FROM payments
WHERE amount <> 0
GROUP BY 1
ORDER BY 1;
