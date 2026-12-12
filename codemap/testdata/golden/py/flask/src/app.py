from flask import Blueprint, Flask, request

app = Flask(__name__)
bp = Blueprint("users", __name__)


@app.route("/users", methods=["GET", "POST"])
def users():
    """List or add users."""
    if request.method == "POST":
        return add_user()
    return list_users()


@bp.get("/health")
def health():
    return "ok"


def add_user():
    return "added"


def list_users():
    return "all"
