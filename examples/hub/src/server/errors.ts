import { Schema } from "effect";

const fields = { message: Schema.String };
export class Invalid extends Schema.TaggedError<Invalid>()("Hub.Invalid", fields) {}
export class Unauthorized extends Schema.TaggedError<Unauthorized>()("Hub.Unauthorized", fields) {}
export class Forbidden extends Schema.TaggedError<Forbidden>()("Hub.Forbidden", fields) {}
export class NotFound extends Schema.TaggedError<NotFound>()("Hub.NotFound", fields) {}
export class Conflict extends Schema.TaggedError<Conflict>()("Hub.Conflict", fields) {}
export class TooLarge extends Schema.TaggedError<TooLarge>()("Hub.TooLarge", fields) {}
export class Unprocessable extends Schema.TaggedError<Unprocessable>()("Hub.Unprocessable", fields) {}

const failure = Schema.Union([Invalid, Unauthorized, Forbidden, NotFound, Conflict, TooLarge, Unprocessable]);
export type RouteFailure = typeof failure.Type;
export const isRouteFailure = Schema.is(failure);

export const status = {
  "Hub.Invalid": 400,
  "Hub.Unauthorized": 401,
  "Hub.Forbidden": 403,
  "Hub.NotFound": 404,
  "Hub.Conflict": 409,
  "Hub.TooLarge": 413,
  "Hub.Unprocessable": 422,
} as const satisfies Record<RouteFailure["_tag"], number>;
