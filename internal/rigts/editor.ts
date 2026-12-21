
import type { Repository, CoercedEnvSchema, PublicCoercedEnvSchema } from "./mapper/repo.aqt";

type Env = EnvOf<CoercedEnvSchema, PublicCoercedEnvSchema>;
