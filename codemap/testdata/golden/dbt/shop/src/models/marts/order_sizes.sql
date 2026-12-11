{% set sizes = run_query("select distinct size from " ~ ref('stg_orders')) %}
select * from {{ ref('stg_orders') }}
