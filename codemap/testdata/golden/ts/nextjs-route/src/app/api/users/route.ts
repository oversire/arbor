import { NextResponse } from 'next/server'

export async function GET(): Promise<NextResponse> {
  const res = await fetch('https://api.example/users')
  return NextResponse.json(await res.json())
}

export const POST = async (req: Request) => {
  return NextResponse.json(await req.json())
}

function helper(): number {
  return 1
}
