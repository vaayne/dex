/* oxlint-disable */
import * as React from "react";
import { cn } from "@/lib/utils";

import { fieldClass } from "./input";

function Textarea({ className, ...props }: React.ComponentProps<"textarea">) {
  return (
    <textarea
      data-slot="textarea"
      className={cn(fieldClass, "block resize-y py-2 leading-6", className)}
      {...props}
    />
  );
}

export { Textarea };
