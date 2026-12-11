select c.id, c.balance, o.amount, k.name as country
from {{ ref('stg_customers') }} c
join {{ ref('stg_orders') }} o on o.customer_id = c.id
left join {{ ref('countries') }} k on k.code = c.country_code
