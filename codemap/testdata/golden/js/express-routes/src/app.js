const express = require('express')
const { list } = require('./users')

const app = express()
const router = express.Router()

// show gives one user.
function show(req, res) {
  res.json({ id: req.params.id })
}

app.get('/users/:id', show)
app.get('/users', list)

router.post('/users/:id/notes', async (req, res) => {
  const body = await fetch('http://notes.example/' + req.params.id, { signal: req.signal })
  res.json(await body.json())
})

app.use('/api', router)
app.listen(3000)
