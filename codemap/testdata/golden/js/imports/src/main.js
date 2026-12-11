import helper from './lib/helper'
import { format as fmt } from './lib/format.js'
import * as util from './lib'
const legacy = require('./lib/legacy')

export function main() {
  helper()
  fmt('x')
  util.trim(' y ')
  legacy.run()
  legacy()
  missing()
}

function missing() {}
