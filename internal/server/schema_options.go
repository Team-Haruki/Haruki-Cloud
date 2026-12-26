package server

import "entgo.io/ent/dialect/sql/schema"

// keepUnknownSchema is passed to every Schema.Create of the server. By default
// ent keeps columns and indexes it does not know but drops CHECK constraints,
// so one an operator added by hand would be gone after the next migration.
var keepUnknownSchema = schema.WithSkipChanges(schema.DropColumn | schema.DropIndex | schema.DropCheck)
