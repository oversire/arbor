select id, {{ cents_to_dollars('balance') }} as balance, country_code
from {{ source('raw', 'customers') }}
