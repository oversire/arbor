import { Base } from './base.js'

export class Store extends Base {
  constructor(db) {
    super()
    this.db = db
  }

  // put saves one row.
  put(row) {
    this.validate(row)
    this.save(row)
    return this.flush()
  }

  save(row) {
    this.db.push(row)
  }

  #hidden() {}
}
