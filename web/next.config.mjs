/** @type {import('next').NextConfig} */
const nextConfig = {
  output: 'export',
  trailingSlash: true,
  images: {
    unoptimized: true,
  },
  typescript: {
    // Type errors must fail the build; the old ignoreBuildErrors=true hid
    // real regressions (see docs/DEEP_REVIEW_2026-09-08.md R37).
    ignoreBuildErrors: false,
  },
}

export default nextConfig
