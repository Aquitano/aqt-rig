
import type { Repository, CoercedEnvSchema, PublicCoercedEnvSchema } from "./mapper/repo.aqt";

type Env = EnvOf<CoercedEnvSchema, PublicCoercedEnvSchema>;

export type ProfileNames<T> = T extends Rig ? T[typeof rigBrand] : string;
