const express = require('express')
const { Pool } = require('pg')
const { total } = require('./total')

const app = express()
const pool = new Pool()

// orders lists the orders of a user.
async function orders(req, res) {
  const rows = await pool.query('SELECT * FROM orders WHERE user_id = $1', [req.params.id])
  res.json(rows.map(total))
}

app.get('/users/:id/orders', orders)

app.post('/orders', async (req, res) => {
  for (const item of req.body.items) {
    await fetch('http://stock.example/' + item.id)
  }
  res.sendStatus(201)
})

app.listen(3000)
