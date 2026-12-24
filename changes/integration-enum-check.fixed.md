- **The package check tries every enum value an integration's input offers.**
  It tried only the default or the first one, so a package could pass and
  still offer an endpoint or a branch that the add then refused. The refusal
  names the value, such as `inputs.properties.region.enum[1]`.
