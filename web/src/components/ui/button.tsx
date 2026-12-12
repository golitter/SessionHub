import type { ComponentProps } from "react"
import { Slot } from "@radix-ui/react-slot"
import { cva, type VariantProps } from "class-variance-authority"
import { cn } from "@/lib/utils"

// shadcn Button variants adapted to the existing SessionHub palette.
const variants = cva(
  "inline-flex items-center justify-center gap-[7px] rounded-[8px] transition-colors motion-reduce:transition-none",
  {
    variants: {
      variant: {
        default:
          "primary min-h-10 rounded-[10px] bg-(--primary) px-[18px] font-medium whitespace-nowrap text-white",
        ghost: "",
        icon: "icon",
        plain: "plain flex",
      },
    },
    defaultVariants: { variant: "default" },
  },
)

type Props = ComponentProps<"button"> & VariantProps<typeof variants> & { asChild?: boolean }

export function Button({ asChild = false, type = "button", className, variant, ...props }: Props) {
  const Component = asChild ? Slot : "button"
  return (
    <Component
      data-slot="button"
      type={asChild ? undefined : type}
      className={cn(variants({ variant }), className)}
      {...props}
    />
  )
}

export function IconButton({ label, ...props }: Props & { label: string }) {
  return <Button variant="icon" title={label} aria-label={label} {...props} />
}
