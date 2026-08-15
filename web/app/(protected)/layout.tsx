import { RequireAuth } from '@/lib/auth-context'

export default function ProtectedLayout({
  children,
}: {
  children: React.ReactNode
}) {
  return <RequireAuth>{children}</RequireAuth>
}
