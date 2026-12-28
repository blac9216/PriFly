# The image of the stack's launcher service: its program and nothing else, so there is no base to pin. The program is
# built before, without cgo, into the folder that compose.yaml names as "program".
FROM scratch
COPY --from=program prifly-launcher /prifly-launcher
ENTRYPOINT ["/prifly-launcher"]
