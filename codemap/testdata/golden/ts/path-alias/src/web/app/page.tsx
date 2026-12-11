import { query } from '@/lib/db'

export default function Page() {
  const rows = query('x')
  return <ul>{rows.map((r) => <li key={r}>{r}</li>)}</ul>
}
