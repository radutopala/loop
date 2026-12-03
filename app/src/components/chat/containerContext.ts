import { createContext } from "react";

// ContainerContext is the agent container the message or tool event shown
// ran in, "" when none: its FileLinks look absolute paths up there too.
export const ContainerContext = createContext<string>("");
