import type { Metadata } from 'next'
import { Inter, JetBrains_Mono } from 'next/font/google'
import { Analytics } from '@vercel/analytics/next'
import './globals.css'
import { ThemeProvider } from '@/components/theme-provider'
import { NavigationGuard } from '@/lib/navigation-guard'
import { AuthProvider } from '@/lib/auth-context'
import { I18nProvider } from '@/lib/i18n'
import { Toaster } from '@/components/ui/sonner'

const inter = Inter({
  subsets: ['latin'],
  variable: '--font-inter',
})

const jetbrainsMono = JetBrains_Mono({
  subsets: ['latin'],
  variable: '--font-jetbrains-mono',
})

export const metadata: Metadata = {
  title: 'Astroxy - Proxy Pool Control Panel',
  description: 'Manage proxies, compare network availability, and connect clients.',
}

export default function RootLayout({
  children,
}: Readonly<{
  children: React.ReactNode
}>) {
  return (
    // lang defaults to the product default locale (zh-CN); the client i18n
    // provider calls setLocale on hydration, which mirrors the active locale
    // onto document.documentElement.lang. suppressHydrationWarning keeps that
    // client-side update from throwing a hydration mismatch on the <html> tag.
    <html lang="zh-CN" suppressHydrationWarning>
      <body className={`${inter.variable} ${jetbrainsMono.variable} font-sans antialiased`}>
        <ThemeProvider
          attribute="class"
          defaultTheme="light"
          enableSystem
          disableTransitionOnChange
        >
          {/* I18nProvider must wrap AuthProvider: AuthProvider calls useI18n()
              (login error mapping, RequireAuth loading text), so it needs the
              i18n context above it. Nesting AuthProvider outside I18nProvider
              throws "useI18n must be used within I18nProvider" during prerender. */}
          <I18nProvider>
            <NavigationGuard><AuthProvider>{children}</AuthProvider></NavigationGuard>
            <Toaster closeButton />
          </I18nProvider>
        </ThemeProvider>
        <Analytics />
      </body>
    </html>
  )
}
