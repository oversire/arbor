{% macro safe_divide(a, b) %}
  {{ return(adapter.dispatch('safe_divide', 'util')(a, b)) }}
{% endmacro %}

{% macro default__safe_divide(a, b) %}
  ({{ a }}) / nullif({{ b }}, 0)
{% endmacro %}
