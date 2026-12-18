/* oxlint-disable */
import { Drawer as DrawerPrimitive } from "@base-ui/react/drawer";

const Drawer = DrawerPrimitive.Root;
const DrawerTitle = DrawerPrimitive.Title;
const DrawerDescription = DrawerPrimitive.Description;

function DrawerContent({ children, ...props }: DrawerPrimitive.Popup.Props) {
  return (
    <DrawerPrimitive.Portal>
      <DrawerPrimitive.Backdrop className="fixed inset-0 z-50 bg-overlay transition-opacity data-ending-style:opacity-0 data-starting-style:opacity-0" />
      <DrawerPrimitive.Viewport className="pointer-events-none fixed inset-0 z-50 flex items-end justify-center">
        <DrawerPrimitive.Popup
          data-slot="drawer-content"
          className="pointer-events-auto flex max-h-[92dvh] w-full max-w-xl translate-y-(--drawer-swipe-movement-y) flex-col overflow-hidden rounded-t-2xl bg-popover text-popover-foreground ring-1 ring-border outline-none transition-transform duration-200 data-ending-style:translate-y-full data-starting-style:translate-y-full data-swiping:transition-none"
          {...props}
        >
          <div
            aria-hidden
            data-slot="drawer-handle"
            className="grid h-6 shrink-0 touch-none place-items-center"
          >
            <span className="h-1 w-10 rounded-full bg-muted-foreground/40" />
          </div>
          <DrawerPrimitive.Content className="flex min-h-0 flex-col">{children}</DrawerPrimitive.Content>
        </DrawerPrimitive.Popup>
      </DrawerPrimitive.Viewport>
    </DrawerPrimitive.Portal>
  );
}

export { Drawer, DrawerContent, DrawerDescription, DrawerTitle };
