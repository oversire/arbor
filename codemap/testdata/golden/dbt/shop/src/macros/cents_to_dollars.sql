{% macro cents_to_dollars(col) %}
  ({{ col }} / 100.0)
{% endmacro %}

{% macro to_cents(col) %}
  {{ cents_to_dollars(col) }} * 10000
{% endmacro %}
