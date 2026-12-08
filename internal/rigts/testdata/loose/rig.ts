// Uses Varlock could have refused, which the helper allows when Varlock wrote no types: every name
// is public text.
import { onPath, profile, rig, shell, vars } from "aqt-rig";

export default rig({
  profiles: {
    lin: profile("linux", (m) => {
      m.text("~/.name", vars.ANY_NAME);
      m.when(vars.MODE.is("work"), () => {});
      m.step("note", { env: { NAME: vars.GIT_EMAIL }, check: onPath("x"), run: shell`echo "$NAME"` });
    }),
  },
});
