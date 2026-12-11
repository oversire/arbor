{{ config(materialized='incremental', unique_key='day') }}

select
  date_trunc('day', created_at) as day,
{% for status in ['paid', 'refunded'] %}
  sum(case when status = '{{ status }}' then amount end) as {{ status }}_amount,
{% endfor %}
  {{ util.safe_divide('sum(amount)', 'count(*)') }} as avg_amount
from {{ ref('stg_orders') }}
{% if is_incremental() %}
where created_at > (select max(day) from {{ this }})
{% endif %}
group by 1
