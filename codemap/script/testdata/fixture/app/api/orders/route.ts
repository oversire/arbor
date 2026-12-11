import { readFile } from 'node:fs/promises'

export async function GET(): Promise<Response> {
  const data = await readFile('orders.json', 'utf8')
  return Response.json(JSON.parse(data))
}
