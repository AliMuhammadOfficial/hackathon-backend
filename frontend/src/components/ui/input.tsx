import * as React from "react"
import { cn } from "cn"

function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        "control w-full px-3 text-sm placeholder:text-muted-foreground file:border-0 file:bg-transparent file:text-sm file:font-medium disabled:pointer-events-none",
        className
      )}
      {...props}
    />
  )
}

export { Input }
