// @ts-check
import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import pagePlugin from "@pelagornis/page";
import { name, repository, author } from "./package.json" with { type: "json" };
import { getLatestReleaseFromUrl } from "./src/lib/github";

// Fall back gracefully so the docs still build offline / before the first release.
const version = await getLatestReleaseFromUrl(repository, process.env.GITHUB_TOKEN)
  .then((release) => release.tag_name.replace(/^v/, ""))
  .catch(() => "dev");

export default defineConfig({
  integrations: [
    starlight({
      title: name,
      description: 'A lightweight MCP Gateway that multiplexes many MCP servers behind one endpoint.',
      favicon: '/assets/favicon-32x32.png', // Opsional: menimpa favicon SVG default Starlight
      head: [
        {
          tag: 'script',
          attrs: { type: 'module', src: '/mermaid.js' },
        },
        // Favicon & Manifest
        {
          tag: 'link',
          attrs: {
            rel: 'apple-touch-icon',
            sizes: '180x180',
            href: '/assets/apple-touch-icon.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/png',
            sizes: '32x32',
            href: '/assets/favicon-32x32.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'icon',
            type: 'image/png',
            sizes: '16x16',
            href: '/assets/favicon-16x16.png',
          },
        },
        {
          tag: 'link',
          attrs: {
            rel: 'manifest',
            href: '/site.webmanifest',
          },
        },
        {
          tag: 'script',
          attrs: { type: 'module', src: '/mermaid.js' },
        },
        // Open Graph Image
        {
          tag: 'meta',
          attrs: {
            property: 'og:image',
            content: '/assets/thumb_nanogate.jpg', // Ganti dengan URL gambar Anda
          },
        },
        // Opsional: Twitter / X Card agar preview gambar tampil besar
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:card',
            content: 'summary_large_image',
          },
        },
        {
          tag: 'meta',
          attrs: {
            name: 'twitter:image',
            content: '/assets/thumb_nanogate.jpg', // Ganti dengan URL gambar Anda
          },
        },
      ],
      social: [
        { icon: 'github', label: 'GitHub', href: 'https://github.com/fiandev/nanogate' },
      ],
      plugins: [
        pagePlugin({
          siteTitle: name,
          navigation: [
            { href: "/getting-started/", label: "Getting started" },
            { href: "/concepts/architecture/", label: "Concepts" },
            { href: "/guides/stdio-mode/", label: "Guides" },
            { href: "/reference/configuration/", label: "Reference" },
            { href: "/roadmap/", label: "Roadmap" },
          ],
          footerText: `© ${new Date().getFullYear()} ${name} v${version} ~ ${author}`
        }),
      ],
      sidebar: [
        {
          label: 'Start here',
          items: [
            { slug: 'getting-started' },
            { slug: 'installation' },
          ],
        },
        {
          label: 'Concepts',
          items: [
            { slug: 'concepts/architecture' },
            { slug: 'concepts/ram-optimization' },
            { slug: 'concepts/namespacing' },
          ],
        },
        {
          label: 'Guides',
          items: [
            { slug: 'guides/stdio-mode' },
            { slug: 'guides/http-mode' },
            { slug: 'guides/adding-servers' },
            { slug: 'guides/environments' },
            { slug: 'guides/security' },
            { slug: 'guides/troubleshooting' },
          ],
        },
        {
          label: 'Reference',
          items: [
            { slug: 'reference/configuration' },
            { slug: 'reference/cli' },
            { slug: 'reference/logs' },
          ],
        },
        { slug: 'roadmap' },
      ],
    }),
  ],
});
