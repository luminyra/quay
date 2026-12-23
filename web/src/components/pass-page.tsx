import type { ReactNode } from "react";

// PassPage is a page before the console. It looks as ward's login page does,
// where most sign-ins happen: the window is a ticket, its words on the field
// and quay's drawing on the stub.
export function PassPage({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="grid min-h-svh bg-[light-dark(#163a9e,#070c1b)] p-3 text-white md:p-5">
      <title>{`${title} · quay`}</title>
      <main className="ticket grid overflow-hidden rounded-3xl bg-[light-dark(#2558e8,#14214a)] [--notch:16px] [--stub:54%] max-md:mask-none max-md:grid-rows-[12.5rem_1fr] md:grid-cols-[var(--stub)_1fr]">
        <div className="flex flex-col items-start gap-7 self-center px-6 py-8 max-md:self-start md:mx-auto md:w-full md:max-w-md md:px-9">{children}</div>
        <div className="drawing grid content-center justify-items-center overflow-hidden border-dashed border-[light-dark(#2558e8,#14214a)] max-md:row-start-1 max-md:border-b-3 md:border-l-3">
          <img src={`${import.meta.env.BASE_URL}cover.webp`} alt="" width={640} height={480} className="max-md:h-56 max-md:w-auto md:w-full" />
        </div>
      </main>
    </div>
  );
}

// passButton is what a PassPage asks to press, in the drawing's apricot.
export const passButton = "h-13 w-full rounded-xl bg-[#ffd27a] text-base font-semibold text-[#14214a] hover:bg-[#ffe0a3] focus-visible:ring-white disabled:bg-[#ffd27a] disabled:text-[#14214a] disabled:opacity-70";

// passOther is another way in, an outline on the field.
export const passOther = "h-12 w-full rounded-xl border-white/45 bg-transparent text-base text-white shadow-none hover:bg-white/12 hover:text-white focus-visible:ring-white [&_svg]:text-white hover:[&_svg]:text-white";

// passHint is the line under a PassPage's title.
export const passHint = "text-base text-[light-dark(#eef3ff,#b9c6e6)]";

// passForm is a form on the field, whose notes and errors are light.
export const passForm = "w-full [--destructive:#fff1ee] **:data-[slot=field-description]:text-[light-dark(#eef3ff,#b9c6e6)]";

// passError is an error on a paper of its own on the field.
export const passError = "[--destructive:light-dark(#a11c12,#ffb4ab)] border-0 bg-[light-dark(#fff0ed,#3b1f2b)] text-[light-dark(#a11c12,#ffb4ab)]";

// Fields on the field are the sheet's white, with the ring of the sidebar.
export const passInput = "h-12 rounded-xl border-white/60 bg-[light-dark(#ffffff,#0c1533)] text-foreground focus-visible:border-sidebar-ring focus-visible:ring-sidebar-ring";
