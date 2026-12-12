// Uses Varlock's types could refuse, which the helper allows when Varlock wrote none: every name
// is public text, which may be unset.
import { env, onPath, profile, rig, shell } from "aqt-rig";
import { argus } from "aqt-rig/argus";

export default rig({
  profiles: {
    lin: profile("linux", (m) => {
      argus(m, { url: "https://hub.example" });
      m.text("~/.name", env.ANY_NAME);
      m.text("~/.editor", env.EDITOR.or("vi"));
      m.when(env.MODE.is("work"), () => {});
      m.step("note", { env: { NAME: env.GIT_EMAIL }, check: onPath("x"), run: shell`echo "$NAME"` });
    }),
  },
});
