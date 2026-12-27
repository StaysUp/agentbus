- **The package check tries every enum value an agent package's input offers.**
  It tried only the default or the first one, so a package could pass and still
  offer a mode, harness or access that the create then refused. The refusal
  names the value, such as `inputs.properties.mode.enum[1]`.
