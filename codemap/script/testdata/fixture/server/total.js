exports.total = function total(order) {
  return order.items.reduce((sum, i) => sum + i.price, 0)
}
