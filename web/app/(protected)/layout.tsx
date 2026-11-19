import { RequireAuth } from '@/lib/auth-context'
import { CheckJobProvider } from '@/lib/check-job-context'
import { CommandPalette } from '@/components/command-palette'

export default function ProtectedLayout({
  children,
}: {
  children: React.ReactNode
}) {
  return <RequireAuth><CheckJobProvider>{children}<CommandPalette /></CheckJobProvider></RequireAuth>
}
