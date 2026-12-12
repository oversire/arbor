from sqlalchemy import text
from sqlalchemy.orm import Session


class OrderRepo:
    """Reads the orders."""

    def __init__(self, session: Session):
        self.session = session

    def recent(self, days):
        """Give the orders of the last days."""
        return self.session.execute(text("SELECT id, total FROM orders WHERE created_at > :since"), {"since": days}).all()

    def count(self):
        return len(self.recent(30))
