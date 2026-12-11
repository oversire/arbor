import { Pool } from 'pg'

const pool = new Pool()
const COUNT = 'SELECT count(*) FROM orders'

export async function findUser(id) {
  return pool.query(`SELECT * FROM users WHERE id=${id}`)
}

export async function countOrders() {
  return pool.query(COUNT)
}

export async function touchAll(ids) {
  for (const id of ids) {
    await pool.query('UPDATE users SET seen = now() WHERE id = ' + id)
  }
}
