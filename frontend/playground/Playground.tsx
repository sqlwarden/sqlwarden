import { IconPackProvider } from '#/lib/icons'
import { ThemeProvider } from '#/components/theme-provider'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '#/components/ui/tabs'
import { TooltipProvider } from '#/components/ui/tooltip'
import { InterfaceFontProvider } from '#/lib/interface-font/context'
import { ThemeLabProvider } from '#/lib/theme-lab/context'
import { PagePreview } from './PagePreview'
import { Appearance } from './Appearance'
import { ControlsGallery, DataGallery, FeedbackGallery, NavigationGallery } from './Galleries'

const galleries = [
  { name: 'Navigation', Exhibit: NavigationGallery },
  { name: 'Controls', Exhibit: ControlsGallery },
  { name: 'Data', Exhibit: DataGallery },
  { name: 'Feedback', Exhibit: FeedbackGallery },
]

export default function Playground() {
  return (
    <ThemeProvider defaultTheme="light" storageKey="playground.theme">
      <InterfaceFontProvider>
        <ThemeLabProvider>
          <IconPackProvider>
            <TooltipProvider>
              <PagePreview>
                <header className="flex items-center gap-3 border-b bg-sidebar px-5 py-3">
                  <img src="/favicon.svg" alt="" width={22} height={22} />
                  <h1 className="font-heading text-base font-semibold">SQLWarden</h1>
                  <span className="text-muted-foreground">/</span>
                  <span className="text-sm">Component playground</span>
                  <a
                    className="ml-auto shrink-0 rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground"
                    href="#home"
                  >
                    Pages →
                  </a>
                </header>
                <main className="mx-auto grid max-w-7xl items-start gap-6 p-4 md:grid-cols-[minmax(0,1fr)_16rem] md:p-8">
                  <Tabs defaultValue="Navigation" className="min-w-0 gap-5">
                    <div className="overflow-x-auto border-b">
                      <TabsList aria-label="Component galleries" variant="line">
                        {galleries.map(({ name }) => (
                          <TabsTrigger key={name} value={name}>
                            {name}
                          </TabsTrigger>
                        ))}
                      </TabsList>
                    </div>
                    {galleries.map(({ name, Exhibit }) => (
                      <TabsContent className="min-w-0" key={name} value={name}>
                        <Exhibit />
                      </TabsContent>
                    ))}
                  </Tabs>
                  <Appearance />
                </main>
              </PagePreview>
            </TooltipProvider>
          </IconPackProvider>
        </ThemeLabProvider>
      </InterfaceFontProvider>
    </ThemeProvider>
  )
}
