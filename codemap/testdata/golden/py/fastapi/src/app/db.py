import sqlite3

conn = sqlite3.connect("app.db")


# load_item reads one row.
def load_item(id):
    return conn.execute("SELECT id, name FROM items WHERE id = ?", (id,)).fetchone()
