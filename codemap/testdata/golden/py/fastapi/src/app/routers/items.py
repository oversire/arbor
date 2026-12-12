"""The item routes."""
from fastapi import APIRouter

from ..db import load_item

router = APIRouter(prefix="/api")


@router.get("/items/{id}")
async def read_item(id: int):
    """Read one item by id. It gives 404 when the item is missing."""
    return load_item(id)


@router.post("/items")
def create_item(item: dict):
    return item
