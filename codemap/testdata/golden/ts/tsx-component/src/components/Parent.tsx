import { useEffect, useState } from 'react'
import { Child } from './Child'

export default function Parent() {
  const [n, setN] = useState(0)
  useEffect(() => {
    fetch('/api/n').then((r) => r.json()).then(setN)
  }, [])
  return (
    <div>
      <Child n={n} />
    </div>
  )
}
