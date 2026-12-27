# Design

Keep the reference count, guards, retirement, cleanup and metadata in one private package. Endpoint assembly initializes metadata before publishing a resource. Use methods to observe retirement, validity, and tracked consumption. Preserve root report types and convert the service snapshot at the endpoint callback. The scheduler and frame retention call the shared service without taking its implementation locks.
