export class Base {
  flush() {
    return true
  }

  validate(row) {
    return row != null
  }
}
