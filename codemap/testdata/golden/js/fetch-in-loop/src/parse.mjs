export function parse(text) {
  return text.split('\n').map((l) => l.trim())
}
