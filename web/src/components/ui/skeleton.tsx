import { cn } from "cn"

function Skeleton({ className, ...props }: React.ComponentProps<"div">) {
  return (
    <div
      data-slot="skeleton"
      className={cn("sweep rounded-md bg-border", className)}
      {...props}
    />
  )
}

export { Skeleton }
