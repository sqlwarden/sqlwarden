import { ThemeSelector } from '#/components/auth/ThemeSelector'
import { useBrand } from '#/lib/brand/brand'
import type { AuthFrameProps } from './authFrame'

export const quietLook = { input: 'quiet-field', button: 'h-11 rounded-xl' }

/** Quiet productivity: one column on an empty page, after Linear and Vercel. */
export function QuietFrame({ title, form }: AuthFrameProps) {
  const brand = useBrand()
  return (
    <main className="quiet-surface flex min-h-full flex-col px-6 py-6">
      <div className="flex justify-end">
        <ThemeSelector />
      </div>
      <div className="m-auto w-full max-w-[22rem] py-10">
        <brand.LogoLockup size={28} className="text-foreground" />
        <h1 className="mt-9 font-heading text-[1.75rem] leading-tight font-semibold tracking-tight">
          {title}
        </h1>
        {form(quietLook)}
      </div>
    </main>
  )
}
